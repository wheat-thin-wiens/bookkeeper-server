//go:build integration

package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"bookkeeper-server/internal/jobs"
	"bookkeeper-server/internal/testutil"
)

func TestWorkerEnqueueDedupeRunAndFail(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := jobs.NewWorker(pool, jobs.Options{
		Logger:      logger,
		MaxAttempts: 2,
	})

	var received string
	w.Register("echo", func(_ context.Context, payload json.RawMessage) error {
		var p struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		received = p.Msg
		return nil
	})

	w.Register("always_fail", func(_ context.Context, _ json.RawMessage) error {
		return errors.New("boom")
	})

	// Enqueue + dedupe_key deduplication while active
	id1, inserted, err := w.Enqueue(ctx, "echo", map[string]string{"msg": "hello"}, "echo:1")
	if err != nil || !inserted {
		t.Fatalf("first Enqueue() = (%v, %v, %v), want inserted=true", id1, inserted, err)
	}
	_, inserted2, err := w.Enqueue(ctx, "echo", map[string]string{"msg": "dup"}, "echo:1")
	if err != nil || inserted2 {
		t.Fatalf("duplicate Enqueue() = (%v, %v), want inserted=false, err=nil", inserted2, err)
	}

	// Claim and run via FOR UPDATE SKIP LOCKED
	ran, err := w.RunOnce(ctx)
	if err != nil || !ran {
		t.Fatalf("RunOnce(echo) = (%v, %v), want (true, nil)", ran, err)
	}
	if received != "hello" {
		t.Errorf("handler received %q, want %q", received, "hello")
	}

	job, err := w.GetJob(ctx, id1)
	if err != nil {
		t.Fatalf("GetJob(id1): %v", err)
	}
	if job.Status != jobs.StatusCompleted || job.Attempts != 1 {
		t.Errorf("completed job = %+v, want status=completed attempts=1", job)
	}

	// Failing job schedules retry on attempt 1, then fails permanently on max_attempts
	failID, inserted, err := w.Enqueue(ctx, "always_fail", nil, "")
	if err != nil || !inserted {
		t.Fatalf("Enqueue(always_fail): %v", err)
	}
	ran, err = w.RunOnce(ctx)
	if err != nil || !ran {
		t.Fatalf("RunOnce(fail 1) = (%v, %v)", ran, err)
	}
	failedOnce, err := w.GetJob(ctx, failID)
	if err != nil {
		t.Fatalf("GetJob(failID): %v", err)
	}
	if failedOnce.Status != jobs.StatusPending || failedOnce.Attempts != 1 || failedOnce.LastError == nil {
		t.Errorf("after 1st failure: %+v, want status=pending attempts=1 last_error!=nil", failedOnce)
	}

	// Force run_after to now so we can execute attempt 2 immediately
	if _, err := pool.Exec(ctx, "UPDATE jobs SET run_after = now() WHERE id = $1", failID); err != nil {
		t.Fatalf("force run_after: %v", err)
	}
	ran, err = w.RunOnce(ctx)
	if err != nil || !ran {
		t.Fatalf("RunOnce(fail 2) = (%v, %v)", ran, err)
	}
	failedPerm, err := w.GetJob(ctx, failID)
	if err != nil {
		t.Fatalf("GetJob(failID 2): %v", err)
	}
	if failedPerm.Status != jobs.StatusFailed || failedPerm.Attempts != 2 {
		t.Errorf("after 2nd failure: %+v, want status=failed attempts=2", failedPerm)
	}
}
