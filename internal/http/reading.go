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
	DeleteAllAnnotations(ctx context.Context, userID, bookID uuid.UUID) (int64, error)
}

// ReadingListService is optionally implemented by ReadingService for personal reading queue management.
type ReadingListService interface {
	ListReadingList(ctx context.Context, userID uuid.UUID) ([]reading.ReadingListItem, error)
	AddToReadingList(ctx context.Context, userID, bookID uuid.UUID) (reading.ReadingListItem, error)
	RemoveFromReadingList(ctx context.Context, userID, bookID uuid.UUID) error
	ReorderReadingList(ctx context.Context, userID uuid.UUID, bookIDs []uuid.UUID) ([]reading.ReadingListItem, error)
}

// PDFHighlightImporter is optionally implemented by ReadingService to import embedded PDF highlights.
type PDFHighlightImporter interface {
	ImportPDFHighlights(ctx context.Context, userID, bookID uuid.UUID) (reading.ImportPDFResult, error)
}

type readingHandler struct {
	reading     ReadingService
	readingList ReadingListService
	importer    PDFHighlightImporter
}

func registerReadingRoutes(protected *gin.RouterGroup, deps Dependencies) {
	if deps.Reading == nil {
		return
	}

	h := &readingHandler{reading: deps.Reading}
	if rl, ok := deps.Reading.(ReadingListService); ok {
		h.readingList = rl
	}
	if imp, ok := deps.Reading.(PDFHighlightImporter); ok {
		h.importer = imp
	}

	protected.GET("/reading/progress", h.listProgress)
	if h.readingList != nil {
		protected.GET("/reading/list", h.listReadingList)
		protected.PUT("/reading/list/reorder", h.reorderReadingList)
		protected.PUT("/reading/list/:bookId", h.addToReadingList)
		protected.DELETE("/reading/list/:bookId", h.removeFromReadingList)
	}

	books := protected.Group("/books/:id")
	books.GET("/progress", h.getProgress)
	books.PUT("/progress", h.upsertProgress)

	books.GET("/bookmarks", h.listBookmarks)
	books.POST("/bookmarks", h.createBookmark)
	books.DELETE("/bookmarks/:bookmarkId", h.deleteBookmark)

	books.GET("/annotations", h.listAnnotations)
	books.POST("/annotations", h.createAnnotation)
	books.DELETE("/annotations", h.deleteAllAnnotations)
	books.PATCH("/annotations/:annotationId", h.updateAnnotation)
	books.DELETE("/annotations/:annotationId", h.deleteAnnotation)
	if h.importer != nil {
		books.POST("/annotations/import-pdf", h.importPDFHighlights)
	}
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

func (h *readingHandler) deleteAllAnnotations(c *gin.Context) {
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

	if _, err := h.reading.DeleteAllAnnotations(c.Request.Context(), user.ID, bookID); err != nil {
		writeReadingError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *readingHandler) importPDFHighlights(c *gin.Context) {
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

	res, err := h.importer.ImportPDFHighlights(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *readingHandler) listReadingList(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	items, err := h.readingList.ListReadingList(c.Request.Context(), user.ID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *readingHandler) addToReadingList(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("bookId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	item, err := h.readingList.AddToReadingList(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h *readingHandler) removeFromReadingList(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	bookID, err := uuid.Parse(c.Param("bookId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	if err := h.readingList.RemoveFromReadingList(c.Request.Context(), user.ID, bookID); err != nil {
		writeReadingError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *readingHandler) reorderReadingList(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	var in reading.ReorderReadingListInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	items, err := h.readingList.ReorderReadingList(c.Request.Context(), user.ID, in.BookIDs)
	if err != nil {
		writeReadingError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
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
