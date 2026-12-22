package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/reading"
)

// ReadingService is the narrow interface required by HTTP reading handlers.
type ReadingService interface {
	UpsertProgress(ctx context.Context, userID, bookID uuid.UUID, in reading.UpsertProgressInput) (reading.Progress, error)
	GetProgress(ctx context.Context, userID, bookID uuid.UUID) (reading.Progress, error)
	ListProgress(ctx context.Context, userID uuid.UUID, limit, offset int32) ([]reading.Progress, error)
	CreateBookmark(ctx context.Context, userID, bookID uuid.UUID, in reading.CreateBookmarkInput) (reading.Bookmark, error)
	ListBookmarks(ctx context.Context, userID, bookID uuid.UUID) ([]reading.Bookmark, error)
	DeleteBookmark(ctx context.Context, userID, bookID, bookmarkID uuid.UUID) error
	CreateAnnotation(ctx context.Context, userID, bookID uuid.UUID, in reading.CreateAnnotationInput) (reading.Annotation, error)
	ListAnnotations(ctx context.Context, userID, bookID uuid.UUID) ([]reading.Annotation, error)
	UpdateAnnotation(ctx context.Context, userID, bookID, annotationID uuid.UUID, in reading.UpdateAnnotationInput) (reading.Annotation, error)
	DeleteAnnotation(ctx context.Context, userID, bookID, annotationID uuid.UUID) error
}

type readingHandler struct {
	reading ReadingService
}

func registerReadingRoutes(protected *gin.RouterGroup, deps Dependencies) {
	if deps.Reading == nil {
		return
	}

	h := &readingHandler{reading: deps.Reading}

	protected.GET("/reading/progress", h.listProgress)

	books := protected.Group("/books/:id")
	books.GET("/progress", h.getProgress)
	books.PUT("/progress", h.upsertProgress)

	books.GET("/bookmarks", h.listBookmarks)
	books.POST("/bookmarks", h.createBookmark)
	books.DELETE("/bookmarks/:bookmarkId", h.deleteBookmark)

	books.GET("/annotations", h.listAnnotations)
	books.POST("/annotations", h.createAnnotation)
	books.PATCH("/annotations/:annotationId", h.updateAnnotation)
	books.DELETE("/annotations/:annotationId", h.deleteAnnotation)
}

func (h *readingHandler) listProgress(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}

	limit, err := parseOptionalInt32(c.Query("limit"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	offset, err := parseOptionalInt32(c.Query("offset"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid offset parameter")
		return
	}

	items, err := h.reading.ListProgress(c.Request.Context(), user.ID, limit, offset)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *readingHandler) getProgress(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	prog, err := h.reading.GetProgress(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, prog)
}

func (h *readingHandler) upsertProgress(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	var in reading.UpsertProgressInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	prog, err := h.reading.UpsertProgress(c.Request.Context(), user.ID, bookID, in)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, prog)
}

func (h *readingHandler) listBookmarks(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	items, err := h.reading.ListBookmarks(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *readingHandler) createBookmark(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	var in reading.CreateBookmarkInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	bm, err := h.reading.CreateBookmark(c.Request.Context(), user.ID, bookID, in)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusCreated, bm)
}

func (h *readingHandler) deleteBookmark(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	bookmarkID, err := uuid.Parse(c.Param("bookmarkId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid bookmark id")
		return
	}

	if err := h.reading.DeleteBookmark(c.Request.Context(), user.ID, bookID, bookmarkID); err != nil {
		writeReadingError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *readingHandler) listAnnotations(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	items, err := h.reading.ListAnnotations(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *readingHandler) createAnnotation(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	var in reading.CreateAnnotationInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	ann, err := h.reading.CreateAnnotation(c.Request.Context(), user.ID, bookID, in)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusCreated, ann)
}

func (h *readingHandler) updateAnnotation(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	annotationID, err := uuid.Parse(c.Param("annotationId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid annotation id")
		return
	}

	var in reading.UpdateAnnotationInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	ann, err := h.reading.UpdateAnnotation(c.Request.Context(), user.ID, bookID, annotationID, in)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, ann)
}

func (h *readingHandler) deleteAnnotation(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	annotationID, err := uuid.Parse(c.Param("annotationId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid annotation id")
		return
	}

	if err := h.reading.DeleteAnnotation(c.Request.Context(), user.ID, bookID, annotationID); err != nil {
		writeReadingError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func writeReadingError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, reading.ErrNotFound):
		writeError(c, http.StatusNotFound, "not found")
	case errors.Is(err, reading.ErrInvalidInput):
		writeError(c, http.StatusBadRequest, err.Error())
	default:
		writeError(c, http.StatusInternalServerError, "internal server error")
	}
}
