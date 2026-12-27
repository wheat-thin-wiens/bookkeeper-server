package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/metadata"
)

// MetadataService is the narrow interface required by HTTP external metadata handlers.
type MetadataService interface {
	Search(ctx context.Context, q metadata.Query) (metadata.SearchResult, error)
	SuggestForBook(ctx context.Context, bookID uuid.UUID) (metadata.SearchResult, error)
}

type metadataHandler struct {
	svc MetadataService
}

func registerMetadataRoutes(protected *gin.RouterGroup, deps Dependencies) {
	if deps.Metadata == nil {
		return
	}

	h := &metadataHandler{svc: deps.Metadata}
	protected.GET("/metadata/search", h.search)
	protected.GET("/books/:id/metadata/suggestions", h.suggestForBook)
}

func (h *metadataHandler) search(c *gin.Context) {
	limit, err := parseOptionalInt32(c.Query("limit"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid limit parameter")
		return
	}

	res, err := h.svc.Search(c.Request.Context(), metadata.Query{
		ISBN:   c.Query("isbn"),
		Title:  c.Query("title"),
		Author: c.Query("author"),
		Limit:  int(limit),
	})
	if err != nil {
		writeMetadataError(c, err)
		return
	}

	c.JSON(http.StatusOK, res)
}

func (h *metadataHandler) suggestForBook(c *gin.Context) {
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	res, err := h.svc.SuggestForBook(c.Request.Context(), bookID)
	if err != nil {
		writeMetadataError(c, err)
		return
	}

	c.JSON(http.StatusOK, res)
}

func writeMetadataError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, metadata.ErrInvalidQuery):
		writeError(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, catalog.ErrNotFound):
		writeError(c, http.StatusNotFound, "not found")
	default:
		writeError(c, http.StatusInternalServerError, "internal server error")
	}
}
