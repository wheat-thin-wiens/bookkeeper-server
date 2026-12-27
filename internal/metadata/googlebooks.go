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

const defaultGoogleBooksBaseURL = "https://www.googleapis.com/books/v1"

// GoogleBooksProvider queries the Google Books Volumes API.
type GoogleBooksProvider struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewGoogleBooksProvider creates a Google Books provider (apiKey is optional).
func NewGoogleBooksProvider(client *http.Client, baseURL, apiKey string) *GoogleBooksProvider {
	if client == nil {
		client = http.DefaultClient
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultGoogleBooksBaseURL
	}
	return &GoogleBooksProvider{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
	}
}

func (p *GoogleBooksProvider) Name() string {
	return "googlebooks"
}

type googleBooksResponse struct {
	Items []googleBooksItem `json:"items"`
}

type googleBooksItem struct {
	ID         string                `json:"id"`
	VolumeInfo googleBooksVolumeInfo `json:"volumeInfo"`
}

type googleBooksVolumeInfo struct {
	Title               string `json:"title"`
	Subtitle            string `json:"subtitle"`
	Authors             []string `json:"authors"`
	Publisher           string `json:"publisher"`
	PublishedDate       string `json:"publishedDate"`
	Description         string `json:"description"`
	Language            string `json:"language"`
	PageCount           int    `json:"pageCount"`
	Categories          []string `json:"categories"`
	IndustryIdentifiers []struct {
		Type       string `json:"type"`
		Identifier string `json:"identifier"`
	} `json:"industryIdentifiers"`
	ImageLinks struct {
		Thumbnail      string `json:"thumbnail"`
		SmallThumbnail string `json:"smallThumbnail"`
	} `json:"imageLinks"`
}

func (p *GoogleBooksProvider) Search(ctx context.Context, q Query) ([]Suggestion, error) {
	var parts []string
	if q.ISBN != "" {
		parts = append(parts, "isbn:"+q.ISBN)
	} else {
		if q.Title != "" {
			parts = append(parts, "intitle:"+q.Title)
		}
		if q.Author != "" {
			parts = append(parts, "inauthor:"+q.Author)
		}
	}

	params := url.Values{}
	params.Set("q", strings.Join(parts, "+"))
	params.Set("maxResults", strconv.Itoa(q.Limit))
	if p.apiKey != "" {
		params.Set("key", p.apiKey)
	}

	endpoint := p.baseURL + "/volumes?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("googlebooks returned status %d", resp.StatusCode)
	}

	var payload googleBooksResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode googlebooks response: %w", err)
	}

	out := make([]Suggestion, 0, len(payload.Items))
	for _, item := range payload.Items {
		vi := item.VolumeInfo
		title := strings.TrimSpace(vi.Title)
		if title == "" {
			continue
		}

		rawISBNs := make([]string, 0, len(vi.IndustryIdentifiers))
		for _, id := range vi.IndustryIdentifiers {
			rawISBNs = append(rawISBNs, id.Identifier)
		}
		isbn10, isbn13 := normalizeISBNs(rawISBNs)

		var pageCount *int
		if vi.PageCount > 0 {
			pc := vi.PageCount
			pageCount = &pc
		}

		var coverURL *string
		rawCover := strings.TrimSpace(vi.ImageLinks.Thumbnail)
		if rawCover == "" {
			rawCover = strings.TrimSpace(vi.ImageLinks.SmallThumbnail)
		}
		if rawCover != "" {
			rawCover = strings.Replace(rawCover, "http://", "https://", 1)
			coverURL = &rawCover
		}

		authors := vi.Authors
		if authors == nil {
			authors = []string{}
		}
		tags := vi.Categories
		if tags == nil {
			tags = []string{}
		}

		out = append(out, Suggestion{
			Provider:      p.Name(),
			ExternalID:    item.ID,
			Title:         title,
			Subtitle:      ptrIfNonEmpty(vi.Subtitle),
			Authors:       authors,
			Description:   ptrIfNonEmpty(vi.Description),
			Publisher:     ptrIfNonEmpty(vi.Publisher),
			PublishedDate: ptrIfNonEmpty(vi.PublishedDate),
			Language:      ptrIfNonEmpty(vi.Language),
			ISBN10:        isbn10,
			ISBN13:        isbn13,
			Tags:          tags,
			PageCount:     pageCount,
			CoverURL:      coverURL,
		})
	}

	return out, nil
}
