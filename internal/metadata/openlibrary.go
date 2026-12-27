package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	defaultOpenLibraryBaseURL = "https://openlibrary.org"
	openLibraryUserAgent      = "bookkeeper-server/0.1"
)

// OpenLibraryProvider queries the Open Library Search API.
type OpenLibraryProvider struct {
	baseURL string
	client  *http.Client
}

// NewOpenLibraryProvider creates an Open Library provider.
func NewOpenLibraryProvider(client *http.Client, baseURL string) *OpenLibraryProvider {
	if client == nil {
		client = http.DefaultClient
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultOpenLibraryBaseURL
	}
	return &OpenLibraryProvider{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
	}
}

func (p *OpenLibraryProvider) Name() string {
	return "openlibrary"
}

type openLibraryResponse struct {
	Docs []openLibraryDoc `json:"docs"`
}

type openLibraryDoc struct {
	Key              string   `json:"key"`
	Title            string   `json:"title"`
	Subtitle         string   `json:"subtitle"`
	AuthorName       []string `json:"author_name"`
	Publisher        []string `json:"publisher"`
	FirstPublishYear int      `json:"first_publish_year"`
	Language         []string `json:"language"`
	ISBN             []string `json:"isbn"`
	Subject          []string `json:"subject"`
	NumberOfPages    int      `json:"number_of_pages_median"`
	CoverI           int      `json:"cover_i"`
}

func (p *OpenLibraryProvider) Search(ctx context.Context, q Query) ([]Suggestion, error) {
	params := url.Values{}
	if q.ISBN != "" {
		params.Set("isbn", q.ISBN)
	} else {
		if q.Title != "" {
			params.Set("title", q.Title)
		}
		if q.Author != "" {
			params.Set("author", q.Author)
		}
	}
	params.Set("limit", strconv.Itoa(q.Limit))
	params.Set("fields", "key,title,subtitle,author_name,publisher,first_publish_year,language,isbn,subject,number_of_pages_median,cover_i")

	endpoint := p.baseURL + "/search.json?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", openLibraryUserAgent)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openlibrary returned status %d", resp.StatusCode)
	}

	var payload openLibraryResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode openlibrary response: %w", err)
	}

	out := make([]Suggestion, 0, len(payload.Docs))
	for _, doc := range payload.Docs {
		title := strings.TrimSpace(doc.Title)
		if title == "" {
			continue
		}

		isbn10, isbn13 := normalizeISBNs(doc.ISBN)

		var publisher *string
		if len(doc.Publisher) > 0 {
			publisher = ptrIfNonEmpty(doc.Publisher[0])
		}
		var publishedDate *string
		if doc.FirstPublishYear > 0 {
			y := strconv.Itoa(doc.FirstPublishYear)
			publishedDate = &y
		}
		var language *string
		if len(doc.Language) > 0 {
			language = ptrIfNonEmpty(doc.Language[0])
		}
		var pageCount *int
		if doc.NumberOfPages > 0 {
			pc := doc.NumberOfPages
			pageCount = &pc
		}
		var coverURL *string
		if doc.CoverI > 0 {
			u := fmt.Sprintf("https://covers.openlibrary.org/b/id/%d-L.jpg", doc.CoverI)
			coverURL = &u
		}

		authors := doc.AuthorName
		if authors == nil {
			authors = []string{}
		}
		tags := doc.Subject
		if len(tags) > 8 {
			tags = tags[:8]
		}
		if tags == nil {
			tags = []string{}
		}

		out = append(out, Suggestion{
			Provider:      p.Name(),
			ExternalID:    doc.Key,
			Title:         title,
			Subtitle:      ptrIfNonEmpty(doc.Subtitle),
			Authors:       authors,
			Publisher:     publisher,
			PublishedDate: publishedDate,
			Language:      language,
			ISBN10:        isbn10,
			ISBN13:        isbn13,
			Tags:          tags,
			PageCount:     pageCount,
			CoverURL:      coverURL,
		})
	}

	return out, nil
}
