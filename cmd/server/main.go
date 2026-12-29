package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/config"
	apphttp "bookkeeper-server/internal/http"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/jobs"
	"bookkeeper-server/internal/metadata"
	"bookkeeper-server/internal/reading"
	"bookkeeper-server/internal/search"
	"bookkeeper-server/internal/storage"
	"bookkeeper-server/migrations"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	slog.SetDefault(logger)

	if cfg.LogLevel != slog.LevelDebug {
		gin.SetMode(gin.ReleaseMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.AutoMigrate {
		logger.Info("applying database migrations")
		if err := migrations.Up(cfg.DatabaseURL); err != nil {
			return err
		}
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(pingCtx)
	cancelPing()
	if err != nil {
		return err
	}

	store, err := storage.NewLocalStore(cfg.LibraryDir, cfg.DerivedDir)
	if err != nil {
		return err
	}

	authSvc := auth.NewService(pool)
	catalogSvc := catalog.NewService(pool)
	readingSvc := reading.NewService(pool).WithPDFImporter(catalogSvc, store, logger)
	searchSvc := search.NewService(pool, catalogSvc)
	httpClient := &http.Client{Timeout: 10 * time.Second}
	metadataSvc := metadata.NewService(
		catalogSvc,
		metadata.NewOpenLibraryProvider(httpClient, ""),
		metadata.NewGoogleBooksProvider(httpClient, "", cfg.GoogleBooksAPIKey),
	)
	ingestSvc := ingest.NewService(store, catalogSvc).WithMetadataSearcher(metadataSvc, logger)

	worker := jobs.NewWorker(pool, jobs.Options{
		Logger: logger,
	})
	worker.Register(ingest.JobKindIngestFile, ingest.NewIngestFileHandler(ingestSvc, logger))

	watcher, err := ingest.NewWatcher(cfg.LibraryDir, worker, logger)
	if err != nil {
		return err
	}

	go worker.Run(ctx)
	go func() {
		if err := watcher.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("library watcher stopped with error", slog.Any("error", err))
		}
	}()

	router := apphttp.NewRouter(apphttp.Dependencies{
		Logger:       logger,
		DB:           pool,
		Auth:         authSvc,
		CookieSecure: cfg.CookieSecure,
		Catalog:      catalogSvc,
		Ingest:       ingestSvc,
		Reading:      readingSvc,
		Search:       searchSvc,
		Metadata:     metadataSvc,
		Store:        store,
	})

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting bookkeeper server", slog.String("addr", cfg.Addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down bookkeeper server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
