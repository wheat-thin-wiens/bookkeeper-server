package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"bookkeeper-server/internal/storage"
)

// Pinger checks downstream connectivity (e.g. pgxpool.Pool).
type Pinger interface {
	Ping(ctx context.Context) error
}

// Dependencies holds the collaborators required by the HTTP router.
type Dependencies struct {
	Logger       *slog.Logger
	DB           Pinger
	Auth         AuthService
	CookieSecure bool
	Catalog      CatalogService
	Ingest       IngestService
	Reading      ReadingService
	Store        storage.Store
}

// NewRouter constructs the Gin engine with middleware and top-level routes.
func NewRouter(deps Dependencies) *gin.Engine {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(requestLogger(logger))

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	r.GET("/readyz", func(c *gin.Context) {
		if deps.DB == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "error": "database not configured"})
			return
		}

		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()

		if err := deps.DB.Ping(ctx); err != nil {
			logger.Warn("readiness check failed", slog.Any("error", err))
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	v1 := r.Group("/api/v1")

	protected := v1.Group("")
	if deps.Auth != nil {
		protected.Use(requireAuth(deps.Auth))
	}

	registerAuthRoutes(v1, protected, deps)
	registerBookRoutes(protected, deps)
	registerReadingRoutes(protected, deps)

	return r
}

func requestLogger(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		query := c.Request.URL.RawQuery

		c.Next()

		attrs := []any{
			slog.String("method", c.Request.Method),
			slog.String("path", path),
			slog.Int("status", c.Writer.Status()),
			slog.Duration("duration", time.Since(start)),
			slog.String("client_ip", c.ClientIP()),
		}
		if query != "" {
			attrs = append(attrs, slog.String("query", query))
		}

		logger.Info("http request", attrs...)
	}
}
