package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"bookkeeper-server/internal/search"
)

// SearchService is the narrow interface required by HTTP search handlers.
type SearchService interface {
	Search(ctx context.Context, params search.Params) (search.Result, error)
}

type searchHandler struct {
	search SearchService
}

func registerSearchRoutes(protected *gin.RouterGroup, deps Dependencies) {
	if deps.Search == nil {
		return
	}

	h := &searchHandler{search: deps.Search}
	protected.GET("/search", h.searchBooks)
}

func (h *searchHandler) searchBooks(c *gin.Context) {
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

	res, err := h.search.Search(c.Request.Context(), search.Params{
		Query:  c.Query("q"),
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		if errors.Is(err, search.ErrInvalidQuery) {
			writeError(c, http.StatusBadRequest, err.Error())
			return
		}
		writeError(c, http.StatusInternalServerError, "internal server error")
		return
	}

	c.JSON(http.StatusOK, res)
}
