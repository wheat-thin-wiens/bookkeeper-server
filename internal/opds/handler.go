package opds

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/search"
)

// CatalogReader defines the read-only catalog operations needed to render OPDS 1.2 feeds.
type CatalogReader interface {
	ListBooks(ctx context.Context, params catalog.ListBooksParams) (catalog.ListBooksResult, error)
	ListAuthors(ctx context.Context) ([]catalog.AuthorSummary, error)
	ListAuthorBooks(ctx context.Context, authorID uuid.UUID) ([]catalog.Book, error)
	ListSeries(ctx context.Context) ([]catalog.Series, error)
	GetSeries(ctx context.Context, seriesID uuid.UUID) (catalog.SeriesDetail, error)
	ListTags(ctx context.Context) ([]catalog.TagSummary, error)
	ListTagBooks(ctx context.Context, tagID uuid.UUID) ([]catalog.Book, error)
}

// Searcher executes full-text book search for OPDS OpenSearch queries.
type Searcher interface {
	Search(ctx context.Context, params search.Params) (search.Result, error)
}

type handler struct {
	catalog CatalogReader
	search  Searcher
}

// RegisterRoutes mounts OPDS 1.2 navigation, acquisition, and OpenSearch endpoints on group.
func RegisterRoutes(group *gin.RouterGroup, cat CatalogReader, srch Searcher) {
	if cat == nil {
		return
	}

	h := &handler{
		catalog: cat,
		search:  srch,
	}

	group.GET("", h.root)
	group.GET("/", h.root)
	group.GET("/opensearch.xml", h.openSearch)
	group.GET("/books", h.allBooks)
	group.GET("/authors", h.authors)
	group.GET("/authors/:id", h.authorBooks)
	group.GET("/series", h.series)
	group.GET("/series/:id", h.seriesBooks)
	group.GET("/tags", h.tags)
	group.GET("/tags/:id", h.tagBooks)
	if srch != nil {
		group.GET("/search", h.searchBooks)
	}
}

func (h *handler) root(c *gin.Context) {
	writeFeed(c, MimeNavigation, BuildRootFeed(time.Now()))
}

func (h *handler) openSearch(c *gin.Context) {
	data, err := MarshalOpenSearch(BuildOpenSearch())
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Data(http.StatusOK, MimeOpenSearch, data)
}

func (h *handler) allBooks(c *gin.Context) {
	limit := parseInt32Query(c.Query("limit"), 24)
	offset := parseInt32Query(c.Query("offset"), 0)

	res, err := h.catalog.ListBooks(c.Request.Context(), catalog.ListBooksParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		writeOPDSError(c, err)
		return
	}

	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:books",
		"All Books",
		pageHref("/opds/books", "", res.Limit, res.Offset),
		res.Items,
		&Pagination{
			BasePath: "/opds/books",
			Limit:    res.Limit,
			Offset:   res.Offset,
			Total:    res.Total,
		},
		time.Now(),
	)
	writeFeed(c, MimeAcquisition, feed)
}

func (h *handler) authors(c *gin.Context) {
	items, err := h.catalog.ListAuthors(c.Request.Context())
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	writeFeed(c, MimeNavigation, BuildAuthorsFeed(items, time.Now()))
}

func (h *handler) authorBooks(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	books, err := h.catalog.ListAuthorBooks(c.Request.Context(), id)
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:author:"+id.String(),
		"Author Books",
		"/opds/authors/"+id.String(),
		books,
		nil,
		time.Now(),
	)
	writeFeed(c, MimeAcquisition, feed)
}

func (h *handler) series(c *gin.Context) {
	items, err := h.catalog.ListSeries(c.Request.Context())
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	writeFeed(c, MimeNavigation, BuildSeriesFeed(items, time.Now()))
}

func (h *handler) seriesBooks(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	detail, err := h.catalog.GetSeries(c.Request.Context(), id)
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:series:"+id.String(),
		detail.Name,
		"/opds/series/"+id.String(),
		detail.Books,
		nil,
		time.Now(),
	)
	writeFeed(c, MimeAcquisition, feed)
}

func (h *handler) tags(c *gin.Context) {
	items, err := h.catalog.ListTags(c.Request.Context())
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	writeFeed(c, MimeNavigation, BuildTagsFeed(items, time.Now()))
}

func (h *handler) tagBooks(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	books, err := h.catalog.ListTagBooks(c.Request.Context(), id)
	if err != nil {
		writeOPDSError(c, err)
		return
	}
	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:tag:"+id.String(),
		"Tagged Books",
		"/opds/tags/"+id.String(),
		books,
		nil,
		time.Now(),
	)
	writeFeed(c, MimeAcquisition, feed)
}

func (h *handler) searchBooks(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	limit := parseInt32Query(c.Query("limit"), 24)
	offset := parseInt32Query(c.Query("offset"), 0)

	res, err := h.search.Search(c.Request.Context(), search.Params{
		Query:  q,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		if errors.Is(err, search.ErrInvalidQuery) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	books := make([]catalog.Book, 0, len(res.Items))
	for _, hit := range res.Items {
		books = append(books, hit.Book)
	}

	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:search",
		"Search: "+res.Query,
		pageHref("/opds/search", res.Query, res.Limit, res.Offset),
		books,
		&Pagination{
			BasePath: "/opds/search",
			Query:    res.Query,
			Limit:    res.Limit,
			Offset:   res.Offset,
			Total:    res.Total,
		},
		time.Now(),
	)
	writeFeed(c, MimeAcquisition, feed)
}

func writeFeed(c *gin.Context, contentType string, feed Feed) {
	data, err := MarshalFeed(feed)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Data(http.StatusOK, contentType, data)
}

func writeOPDSError(c *gin.Context, err error) {
	if errors.Is(err, catalog.ErrNotFound) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.AbortWithStatus(http.StatusInternalServerError)
}

func parseInt32Query(raw string, fallback int32) int32 {
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return fallback
	}
	return int32(v)
}
