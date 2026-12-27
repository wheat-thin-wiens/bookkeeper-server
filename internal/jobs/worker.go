package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/db"
)

const (
	defaultMaxAttempts  int32 = 5
	defaultPollInterval       = 1 * time.Second
	defaultStaleTimeout       = 10 * time.Minute
	baseRetryDelay            = 5 * time.Second
	maxRetryDelay             = 15 * time.Minute
)

// Options tunes worker polling and retry behavior.
type Options struct {
	Logger       *slog.Logger
	PollInterval time.Duration
	Concurrency  int
	MaxAttempts  int32
	StaleTimeout time.Duration
}

// Worker manages enqueuing and executing background jobs backed by PostgreSQL
// using FOR UPDATE SKIP LOCKED.
type Worker struct {
	queries      *db.Queries
	logger       *slog.Logger
	pollInterval time.Duration
	concurrency  int
	maxAttempts  int32
	staleTimeout time.Duration

	mu       sync.RWMutex
	handlers map[string]HandlerFunc
	wakeCh   chan struct{}
}

// NewWorker constructs a Postgres-backed background job worker.
func NewWorker(pool *pgxpool.Pool, opts Options) *Worker {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = 2
	}
	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttempts
	}
	staleTimeout := opts.StaleTimeout
	if staleTimeout <= 0 {
		staleTimeout = defaultStaleTimeout
	}

	return &Worker{
		queries:      db.New(pool),
		logger:       logger,
		pollInterval: pollInterval,
		concurrency:  concurrency,
		maxAttempts:  maxAttempts,
		staleTimeout: staleTimeout,
		handlers:     make(map[string]HandlerFunc),
		wakeCh:       make(chan struct{}, 1),
	}
}

// Register binds a handler function to a job kind.
func (w *Worker) Register(kind string, fn HandlerFunc) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.handlers[kind] = fn
}

// Enqueue adds a new pending job to Postgres.
// If dedupeKey is non-empty and an active (pending/running) job with the same key already exists,
// Enqueue returns (uuid.Nil, false, nil) without inserting a duplicate.
func (w *Worker) Enqueue(ctx context.Context, kind string, payload any, dedupeKey string) (uuid.UUID, bool, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return uuid.Nil, false, errors.New("jobs: kind is required")
	}

	rawPayload := []byte("{}")
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return uuid.Nil, false, fmt.Errorf("jobs: marshal payload: %w", err)
		}
		rawPayload = b
	}

	var dedupePtr *string
	if k := strings.TrimSpace(dedupeKey); k != "" {
		dedupePtr = &k
	}

	row, err := w.queries.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind:        kind,
		Payload:     rawPayload,
		MaxAttempts: w.maxAttempts,
		RunAfter:    time.Now().UTC(),
		DedupeKey:   dedupePtr,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, fmt.Errorf("jobs: enqueue %q: %w", kind, err)
	}

	// Signal idle worker goroutines immediately.
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}

	return row.ID, true, nil
}

// GetJob fetches a single job by ID.
func (w *Worker) GetJob(ctx context.Context, id uuid.UUID) (Job, error) {
	row, err := w.queries.GetJobByID(ctx, id)
	if err != nil {
		return Job{}, err
	}
	return mapJob(row), nil
}

// RunOnce claims and executes at most one runnable job.
// Returns (true, nil) if a job was claimed and processed, or (false, nil) if the queue is empty.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	row, err := w.queries.ClaimNextJob(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("jobs: claim next job: %w", err)
	}

	w.execute(ctx, row)
	return true, nil
}

// Run starts the background worker goroutines and blocks until ctx is canceled.
func (w *Worker) Run(ctx context.Context) {
	staleBefore := time.Now().UTC().Add(-w.staleTimeout)
	if count, err := w.queries.RequeueStaleJobs(ctx, &staleBefore); err != nil {
		w.logger.Warn("failed to requeue stale jobs", slog.Any("error", err))
	} else if count > 0 {
		w.logger.Info("requeued stale jobs", slog.Int64("count", count))
	}

	var wg sync.WaitGroup
	for i := 0; i < w.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx)
		}()
	}
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		processed, err := w.RunOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.logger.Error("job worker poll error", slog.Any("error", err))
		}
		if processed {
			// Drain immediately if more jobs are waiting.
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-w.wakeCh:
		case <-ticker.C:
		}
	}
}

func (w *Worker) execute(ctx context.Context, row db.Job) {
	w.mu.RLock()
	handler, ok := w.handlers[row.Kind]
	w.mu.RUnlock()

	if !ok {
		errMsg := fmt.Sprintf("no handler registered for job kind %q", row.Kind)
		w.logger.Error("failing job with unknown kind", slog.String("job_id", row.ID.String()), slog.String("kind", row.Kind))
		_ = w.queries.FailJob(context.Background(), db.FailJobParams{
			ID:        row.ID,
			LastError: &errMsg,
		})
		return
	}

	err := handler(ctx, row.Payload)
	if err == nil {
		if completeErr := w.queries.CompleteJob(context.Background(), row.ID); completeErr != nil {
			w.logger.Error("failed to mark job completed", slog.String("job_id", row.ID.String()), slog.Any("error", completeErr))
		}
		return
	}

	errMsg := err.Error()
	if row.Attempts >= row.MaxAttempts {
		w.logger.Error("job failed permanently",
			slog.String("job_id", row.ID.String()),
			slog.String("kind", row.Kind),
			slog.Int("attempts", int(row.Attempts)),
			slog.Any("error", err),
		)
		_ = w.queries.FailJob(context.Background(), db.FailJobParams{
			ID:        row.ID,
			LastError: &errMsg,
		})
		return
	}

	delay := RetryBackoff(row.Attempts)
	nextRun := time.Now().UTC().Add(delay)
	w.logger.Warn("job failed; scheduling retry",
		slog.String("job_id", row.ID.String()),
		slog.String("kind", row.Kind),
		slog.Int("attempt", int(row.Attempts)),
		slog.Duration("retry_in", delay),
		slog.Any("error", err),
	)
	_ = w.queries.RetryJob(context.Background(), db.RetryJobParams{
		ID:        row.ID,
		RunAfter:  nextRun,
		LastError: &errMsg,
	})
}

// RetryBackoff computes exponential backoff capped at maxRetryDelay.
func RetryBackoff(attempts int32) time.Duration {
	if attempts <= 1 {
		return baseRetryDelay
	}
	shift := min(int(attempts-1), 10)
	d := baseRetryDelay * (1 << shift)
	if d > maxRetryDelay {
		return maxRetryDelay
	}
	return d
}

func mapJob(row db.Job) Job {
	return Job{
		ID:          row.ID,
		Kind:        row.Kind,
		Payload:     row.Payload,
		Status:      row.Status,
		Attempts:    row.Attempts,
		MaxAttempts: row.MaxAttempts,
		RunAfter:    row.RunAfter,
		LockedAt:    row.LockedAt,
		LastError:   row.LastError,
		DedupeKey:   row.DedupeKey,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}
}
