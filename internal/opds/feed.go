package opds

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"bookkeeper-server/internal/catalog"
)

const (
	AtomNS = "http://www.w3.org/2005/Atom"
	DCNS   = "http://purl.org/dc/terms/"
	OPDSNS = "http://opds-spec.org/2010/catalog"

	MimeNavigation  = "application/atom+xml;profile=opds-catalog;kind=navigation;charset=utf-8"
	MimeAcquisition = "application/atom+xml;profile=opds-catalog;kind=acquisition;charset=utf-8"
	MimeOpenSearch  = "application/opensearchdescription+xml;charset=utf-8"

	RelSelf        = "self"
	RelStart       = "start"
	RelSearch      = "search"
	RelSubsection  = "subsection"
	RelNext        = "next"
	RelPrevious    = "previous"
	RelAcquisition = "http://opds-spec.org/acquisition"
	RelImage       = "http://opds-spec.org/image"
	RelThumbnail   = "http://opds-spec.org/image/thumbnail"
)

// Feed represents an Atom 1.0 / OPDS 1.2 catalog feed.
type Feed struct {
	XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	DC      string   `xml:"xmlns:dc,attr"`
	OPDS    string   `xml:"xmlns:opds,attr"`
	ID      string   `xml:"id"`
	Title   string   `xml:"title"`
	Updated string   `xml:"updated"`
	Links   []Link   `xml:"link"`
	Entries []Entry  `xml:"entry"`
}

// Entry represents a navigation item or book acquisition item in an OPDS feed.
type Entry struct {
	ID        string     `xml:"id"`
	Title     string     `xml:"title"`
	Updated   string     `xml:"updated"`
	Authors   []Author   `xml:"author,omitempty"`
	Summary   *Text      `xml:"summary,omitempty"`
	Content   *Text      `xml:"content,omitempty"`
	Publisher string     `xml:"dc:publisher,omitempty"`
	Language  string     `xml:"dc:language,omitempty"`
	Issued    string     `xml:"dc:issued,omitempty"`
	Categories []Category `xml:"category,omitempty"`
	Links     []Link     `xml:"link"`
}

// Author represents an Atom author element.
type Author struct {
	Name string `xml:"name"`
}

// Text represents a typed Atom text construct.
type Text struct {
	Type string `xml:"type,attr,omitempty"`
	Body string `xml:",chardata"`
}

// Category represents an Atom category (tag).
type Category struct {
	Term  string `xml:"term,attr"`
	Label string `xml:"label,attr,omitempty"`
}

// Link represents an Atom/OPDS link element.
type Link struct {
	Rel   string `xml:"rel,attr"`
	Href  string `xml:"href,attr"`
	Type  string `xml:"type,attr,omitempty"`
	Title string `xml:"title,attr,omitempty"`
}

// OpenSearchDescription is the OpenSearch 1.1 XML descriptor for OPDS search clients.
type OpenSearchDescription struct {
	XMLName     xml.Name        `xml:"http://a9.com/-/spec/opensearch/1.1/ OpenSearchDescription"`
	ShortName   string          `xml:"ShortName"`
	Description string          `xml:"Description"`
	URL         []OpenSearchURL `xml:"Url"`
}

// OpenSearchURL describes the search endpoint template.
type OpenSearchURL struct {
	Type     string `xml:"type,attr"`
	Template string `xml:"template,attr"`
}

// MarshalFeed serializes a Feed with the standard XML declaration header.
func MarshalFeed(f Feed) ([]byte, error) {
	body, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

// MarshalOpenSearch serializes an OpenSearchDescription with the XML header.
func MarshalOpenSearch(desc OpenSearchDescription) ([]byte, error) {
	body, err := xml.MarshalIndent(desc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

// BuildOpenSearch constructs the OpenSearch descriptor pointing to /opds/search.
func BuildOpenSearch() OpenSearchDescription {
	return OpenSearchDescription{
		ShortName:   "Bookkeeper",
		Description: "Search books in Bookkeeper",
		URL: []OpenSearchURL{
			{
				Type:     "application/atom+xml;profile=opds-catalog;kind=acquisition",
				Template: "/opds/search?q={searchTerms}",
			},
		},
	}
}

// BuildRootFeed builds the top-level OPDS 1.2 navigation catalog.
func BuildRootFeed(now time.Time) Feed {
	ts := now.UTC().Format(time.RFC3339)
	return Feed{
		DC:      DCNS,
		OPDS:    OPDSNS,
		ID:      "urn:bookkeeper:opds:root",
		Title:   "Bookkeeper",
		Updated: ts,
		Links:   baseLinks("/opds", MimeNavigation),
		Entries: []Entry{
			navEntry("urn:bookkeeper:opds:books", "All Books", "Browse all books in the library", "/opds/books", MimeAcquisition, ts),
			navEntry("urn:bookkeeper:opds:authors", "Authors", "Browse books by author", "/opds/authors", MimeNavigation, ts),
			navEntry("urn:bookkeeper:opds:series", "Series", "Browse books by series", "/opds/series", MimeNavigation, ts),
			navEntry("urn:bookkeeper:opds:tags", "Tags", "Browse books by tag", "/opds/tags", MimeNavigation, ts),
		},
	}
}

// BuildAuthorsFeed builds a navigation feed of all authors.
func BuildAuthorsFeed(authors []catalog.AuthorSummary, now time.Time) Feed {
	ts := now.UTC().Format(time.RFC3339)
	entries := make([]Entry, 0, len(authors))
	for _, a := range authors {
		summary := fmt.Sprintf("%d book(s)", a.BookCount)
		entries = append(entries, navEntry(
			"urn:uuid:"+a.ID.String(),
			a.Name,
			summary,
			"/opds/authors/"+a.ID.String(),
			MimeAcquisition,
			a.CreatedAt.UTC().Format(time.RFC3339),
		))
	}
	return Feed{
		DC:      DCNS,
		OPDS:    OPDSNS,
		ID:      "urn:bookkeeper:opds:authors",
		Title:   "Authors",
		Updated: ts,
		Links:   baseLinks("/opds/authors", MimeNavigation),
		Entries: entries,
	}
}

// BuildSeriesFeed builds a navigation feed of all series.
func BuildSeriesFeed(series []catalog.Series, now time.Time) Feed {
	ts := now.UTC().Format(time.RFC3339)
	entries := make([]Entry, 0, len(series))
	for _, s := range series {
		summary := fmt.Sprintf("%d book(s)", s.BookCount)
		entries = append(entries, navEntry(
			"urn:uuid:"+s.ID.String(),
			s.Name,
			summary,
			"/opds/series/"+s.ID.String(),
			MimeAcquisition,
			s.CreatedAt.UTC().Format(time.RFC3339),
		))
	}
	return Feed{
		DC:      DCNS,
		OPDS:    OPDSNS,
		ID:      "urn:bookkeeper:opds:series",
		Title:   "Series",
		Updated: ts,
		Links:   baseLinks("/opds/series", MimeNavigation),
		Entries: entries,
	}
}

// BuildTagsFeed builds a navigation feed of all tags.
func BuildTagsFeed(tags []catalog.TagSummary, now time.Time) Feed {
	ts := now.UTC().Format(time.RFC3339)
	entries := make([]Entry, 0, len(tags))
	for _, t := range tags {
		summary := fmt.Sprintf("%d book(s)", t.BookCount)
		entries = append(entries, navEntry(
			"urn:uuid:"+t.ID.String(),
			t.Name,
			summary,
			"/opds/tags/"+t.ID.String(),
			MimeAcquisition,
			t.CreatedAt.UTC().Format(time.RFC3339),
		))
	}
	return Feed{
		DC:      DCNS,
		OPDS:    OPDSNS,
		ID:      "urn:bookkeeper:opds:tags",
		Title:   "Tags",
		Updated: ts,
		Links:   baseLinks("/opds/tags", MimeNavigation),
		Entries: entries,
	}
}

// Pagination configures optional next/previous links on an acquisition feed.
type Pagination struct {
	BasePath string
	Query    string
	Limit    int32
	Offset   int32
	Total    int64
}

// BuildAcquisitionFeed builds an OPDS 1.2 acquisition feed for a slice of books.
func BuildAcquisitionFeed(id, title, selfHref string, books []catalog.Book, page *Pagination, now time.Time) Feed {
	ts := now.UTC().Format(time.RFC3339)
	links := baseLinks(selfHref, MimeAcquisition)

	if page != nil && page.Limit > 0 {
		if page.Offset > 0 {
			prevOffset := max(page.Offset-page.Limit, 0)
			links = append(links, Link{
				Rel:  RelPrevious,
				Href: pageHref(page.BasePath, page.Query, page.Limit, prevOffset),
				Type: MimeAcquisition,
			})
		}
		if int64(page.Offset)+int64(page.Limit) < page.Total {
			nextOffset := page.Offset + page.Limit
			links = append(links, Link{
				Rel:  RelNext,
				Href: pageHref(page.BasePath, page.Query, page.Limit, nextOffset),
				Type: MimeAcquisition,
			})
		}
	}

	entries := make([]Entry, 0, len(books))
	for _, b := range books {
		entries = append(entries, bookEntry(b))
	}

	return Feed{
		DC:      DCNS,
		OPDS:    OPDSNS,
		ID:      id,
		Title:   title,
		Updated: ts,
		Links:   links,
		Entries: entries,
	}
}

func bookEntry(b catalog.Book) Entry {
	authors := make([]Author, 0, len(b.Authors))
	for _, a := range b.Authors {
		authors = append(authors, Author{Name: a.Name})
	}

	categories := make([]Category, 0, len(b.Tags))
	for _, t := range b.Tags {
		categories = append(categories, Category{Term: t, Label: t})
	}

	links := make([]Link, 0, len(b.Files)+2)
	if b.HasCover {
		coverHref := "/api/v1/books/" + b.ID.String() + "/cover"
		links = append(links,
			Link{Rel: RelImage, Href: coverHref, Type: "image/jpeg"},
			Link{Rel: RelThumbnail, Href: coverHref, Type: "image/jpeg"},
		)
	}
	for _, f := range b.Files {
		links = append(links, Link{
			Rel:   RelAcquisition,
			Href:  fmt.Sprintf("/api/v1/books/%s/files/%s?download=true", b.ID.String(), f.ID.String()),
			Type:  f.MimeType,
			Title: f.OriginalFilename,
		})
	}

	e := Entry{
		ID:         "urn:uuid:" + b.ID.String(),
		Title:      b.Title,
		Updated:    b.UpdatedAt.UTC().Format(time.RFC3339),
		Authors:    authors,
		Categories: categories,
		Links:      links,
	}
	if b.Description != nil && *b.Description != "" {
		e.Summary = &Text{Type: "text", Body: *b.Description}
	}
	if b.Publisher != nil {
		e.Publisher = *b.Publisher
	}
	if b.Language != nil {
		e.Language = *b.Language
	}
	if b.PublishedDate != nil {
		e.Issued = *b.PublishedDate
	}
	return e
}

func navEntry(id, title, summary, href, mediaType, updated string) Entry {
	return Entry{
		ID:      id,
		Title:   title,
		Updated: updated,
		Content: &Text{Type: "text", Body: summary},
		Links: []Link{
			{Rel: RelSubsection, Href: href, Type: mediaType},
		},
	}
}

func baseLinks(selfHref, selfType string) []Link {
	return []Link{
		{Rel: RelSelf, Href: selfHref, Type: selfType},
		{Rel: RelStart, Href: "/opds", Type: MimeNavigation},
		{Rel: RelSearch, Href: "/opds/opensearch.xml", Type: MimeOpenSearch, Title: "Search Bookkeeper"},
	}
}

func pageHref(basePath, query string, limit, offset int32) string {
	v := url.Values{}
	if query != "" {
		v.Set("q", query)
	}
	v.Set("limit", strconv.Itoa(int(limit)))
	v.Set("offset", strconv.Itoa(int(offset)))
	return basePath + "?" + v.Encode()
}
