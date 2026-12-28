package http

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
)

// CatalogCollectionsService provides authors, tags, series, and shelves operations.
type CatalogCollectionsService interface {
	ListAuthors(ctx context.Context) ([]catalog.AuthorSummary, error)
	ListAuthorBooks(ctx context.Context, authorID uuid.UUID) ([]catalog.Book, error)
	ListTags(ctx context.Context) ([]catalog.TagSummary, error)
	ListTagBooks(ctx context.Context, tagID uuid.UUID) ([]catalog.Book, error)

	ListSeries(ctx context.Context) ([]catalog.Series, error)
	GetSeries(ctx context.Context, seriesID uuid.UUID) (catalog.SeriesDetail, error)
	CreateSeries(ctx context.Context, in catalog.CreateSeriesInput) (catalog.Series, error)
	UpdateSeries(ctx context.Context, seriesID uuid.UUID, in catalog.UpdateSeriesInput) (catalog.Series, error)
	DeleteSeries(ctx context.Context, seriesID uuid.UUID) error

	ListShelves(ctx context.Context, userID uuid.UUID) ([]catalog.Shelf, error)
	GetShelf(ctx context.Context, userID, shelfID uuid.UUID) (catalog.ShelfDetail, error)
	CreateShelf(ctx context.Context, userID uuid.UUID, in catalog.CreateShelfInput) (catalog.Shelf, error)
	UpdateShelf(ctx context.Context, userID, shelfID uuid.UUID, in catalog.UpdateShelfInput) (catalog.Shelf, error)
	DeleteShelf(ctx context.Context, userID, shelfID uuid.UUID) error
	AddBookToShelf(ctx context.Context, userID, shelfID, bookID uuid.UUID) error
	RemoveBookFromShelf(ctx context.Context, userID, shelfID, bookID uuid.UUID) error
	ListBookShelves(ctx context.Context, userID, bookID uuid.UUID) ([]catalog.Shelf, error)
}

type catalogCollectionsHandler struct {
	svc CatalogCollectionsService
}

func registerCatalogCollectionRoutes(protected *gin.RouterGroup, deps Dependencies) {
	col, ok := deps.Catalog.(CatalogCollectionsService)
	if !ok || col == nil {
		return
	}

	h := &catalogCollectionsHandler{svc: col}

	protected.GET("/authors", h.listAuthors)
	protected.GET("/authors/:id/books", h.listAuthorBooks)

	protected.GET("/tags", h.listTags)
	protected.GET("/tags/:id/books", h.listTagBooks)

	series := protected.Group("/series")
	series.GET("", h.listSeries)
	series.POST("", h.createSeries)
	series.GET("/:id", h.getSeries)
	series.PATCH("/:id", h.updateSeries)
	series.DELETE("/:id", h.deleteSeries)

	shelves := protected.Group("/shelves")
	shelves.GET("", h.listShelves)
	shelves.POST("", h.createShelf)
	shelves.GET("/:id", h.getShelf)
	shelves.PATCH("/:id", h.updateShelf)
	shelves.DELETE("/:id", h.deleteShelf)
	shelves.PUT("/:id/books/:bookId", h.addBookToShelf)
	shelves.DELETE("/:id/books/:bookId", h.removeBookFromShelf)

	protected.GET("/books/:id/shelves", h.listBookShelves)
}

func (h *catalogCollectionsHandler) listAuthors(c *gin.Context) {
	items, err := h.svc.ListAuthors(c.Request.Context())
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) listAuthorBooks(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid author id")
		return
	}
	items, err := h.svc.ListAuthorBooks(c.Request.Context(), id)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) listTags(c *gin.Context) {
	items, err := h.svc.ListTags(c.Request.Context())
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) listTagBooks(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid tag id")
		return
	}
	items, err := h.svc.ListTagBooks(c.Request.Context(), id)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) listSeries(c *gin.Context) {
	items, err := h.svc.ListSeries(c.Request.Context())
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) getSeries(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid series id")
		return
	}
	detail, err := h.svc.GetSeries(c.Request.Context(), id)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *catalogCollectionsHandler) createSeries(c *gin.Context) {
	var in catalog.CreateSeriesInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	s, err := h.svc.CreateSeries(c.Request.Context(), in)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusCreated, s)
}

func (h *catalogCollectionsHandler) updateSeries(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid series id")
		return
	}
	var in catalog.UpdateSeriesInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	s, err := h.svc.UpdateSeries(c.Request.Context(), id, in)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, s)
}

func (h *catalogCollectionsHandler) deleteSeries(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid series id")
		return
	}
	if err := h.svc.DeleteSeries(c.Request.Context(), id); err != nil {
		writeDomainError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *catalogCollectionsHandler) listShelves(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	items, err := h.svc.ListShelves(c.Request.Context(), user.ID)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *catalogCollectionsHandler) getShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid shelf id")
		return
	}
	detail, err := h.svc.GetShelf(c.Request.Context(), user.ID, id)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *catalogCollectionsHandler) createShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	var in catalog.CreateShelfInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	shelf, err := h.svc.CreateShelf(c.Request.Context(), user.ID, in)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusCreated, shelf)
}

func (h *catalogCollectionsHandler) updateShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid shelf id")
		return
	}
	var in catalog.UpdateShelfInput
	if err := c.ShouldBindJSON(&in); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	shelf, err := h.svc.UpdateShelf(c.Request.Context(), user.ID, id, in)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, shelf)
}

func (h *catalogCollectionsHandler) deleteShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid shelf id")
		return
	}
	if err := h.svc.DeleteShelf(c.Request.Context(), user.ID, id); err != nil {
		writeDomainError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *catalogCollectionsHandler) addBookToShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	shelfID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid shelf id")
		return
	}
	bookID, err := uuid.Parse(c.Param("bookId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	if err := h.svc.AddBookToShelf(c.Request.Context(), user.ID, shelfID, bookID); err != nil {
		writeDomainError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *catalogCollectionsHandler) removeBookFromShelf(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	shelfID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid shelf id")
		return
	}
	bookID, err := uuid.Parse(c.Param("bookId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	if err := h.svc.RemoveBookFromShelf(c.Request.Context(), user.ID, shelfID, bookID); err != nil {
		writeDomainError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *catalogCollectionsHandler) listBookShelves(c *gin.Context) {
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
	items, err := h.svc.ListBookShelves(c.Request.Context(), user.ID, bookID)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
