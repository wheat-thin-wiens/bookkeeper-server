package opds

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
)

func TestBuildAndMarshalRootFeed(t *testing.T) {
	feed := BuildRootFeed(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	data, err := MarshalFeed(feed)
	if err != nil {
		t.Fatalf("MarshalFeed() error = %v", err)
	}

	xmlStr := string(data)
	if !strings.HasPrefix(xmlStr, xml.Header) {
		t.Errorf("expected XML header prefix")
	}
	for _, want := range []string{
		`href="/opds/books"`,
		`href="/opds/authors"`,
		`href="/opds/series"`,
		`href="/opds/tags"`,
		`href="/opds/opensearch.xml"`,
	} {
		if !strings.Contains(xmlStr, want) {
			t.Errorf("root feed XML missing %s", want)
		}
	}
}

func TestBuildAcquisitionFeedAndPagination(t *testing.T) {
	bookID := uuid.New()
	fileID := uuid.New()
	desc := "A classic systems textbook."
	pub := "MIT Press"

	books := []catalog.Book{
		{
			ID:          bookID,
			Title:       "SICP",
			Description: &desc,
			Publisher:   &pub,
			HasCover:    true,
			Authors:     []catalog.Author{{Name: "Harold Abelson"}},
			Tags:        []string{"lisp", "cs"},
			Files: []catalog.BookFile{
				{
					ID:               fileID,
					BookID:           bookID,
					Format:           "pdf",
					MimeType:         "application/pdf",
					OriginalFilename: "sicp.pdf",
				},
			},
			UpdatedAt: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
		},
	}

	feed := BuildAcquisitionFeed(
		"urn:bookkeeper:opds:books",
		"All Books",
		"/opds/books?limit=1&offset=1",
		books,
		&Pagination{BasePath: "/opds/books", Limit: 1, Offset: 1, Total: 3},
		time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
	)

	data, err := MarshalFeed(feed)
	if err != nil {
		t.Fatalf("MarshalFeed(acquisition) error = %v", err)
	}
	xmlStr := string(data)

	for _, want := range []string{
		`<id>urn:uuid:` + bookID.String() + `</id>`,
		`rel="http://opds-spec.org/acquisition"`,
		`type="application/pdf"`,
		`href="/api/v1/books/` + bookID.String() + `/files/` + fileID.String() + `?download=true"`,
		`rel="http://opds-spec.org/image"`,
		`rel="previous"`,
		`rel="next"`,
	} {
		if !strings.Contains(xmlStr, want) {
			t.Errorf("acquisition feed XML missing %s\n%s", want, xmlStr)
		}
	}
}

func TestMarshalOpenSearch(t *testing.T) {
	data, err := MarshalOpenSearch(BuildOpenSearch())
	if err != nil {
		t.Fatalf("MarshalOpenSearch() error = %v", err)
	}
	if !strings.Contains(string(data), `/opds/search?q={searchTerms}`) {
		t.Errorf("OpenSearch XML missing template URL: %s", string(data))
	}
}
