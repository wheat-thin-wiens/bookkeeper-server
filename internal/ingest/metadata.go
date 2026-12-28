package ingest

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	// ErrUnsupportedFormat is returned when an uploaded file is not a supported book format.
	ErrUnsupportedFormat = errors.New("ingest: unsupported book format")
	// ErrEmptyFile is returned when an uploaded file has zero bytes.
	ErrEmptyFile = errors.New("ingest: empty file")
)

// ExtractedMetadata holds metadata and optional cover image extracted from a book file.
type ExtractedMetadata struct {
	Title         string
	Subtitle      *string
	Description   *string
	Publisher     *string
	PublishedDate *string
	Language      *string
	ISBN10        *string
	ISBN13        *string
	Authors       []string
	Tags          []string
	PageCount     *int32
	CoverData     []byte
	CoverExt      string
}

func detectFormat(filename string) (format string, mimeType string, err error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	switch ext {
	case "epub":
		return "epub", "application/epub+zip", nil
	case "pdf":
		return "pdf", "application/pdf", nil
	default:
		return "", "", ErrUnsupportedFormat
	}
}

func fallbackTitleFromFilename(filename string) string {
	base := filepath.Base(filename)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	name = strings.NewReplacer("_", " ", "-", " ").Replace(name)
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "Untitled"
	}
	return name
}

func parseISBN(raw string) (isbn10, isbn13 *string) {
	cleaned := strings.ToUpper(raw)
	cleaned = strings.TrimPrefix(cleaned, "URN:ISBN:")
	cleaned = strings.TrimPrefix(cleaned, "ISBN:")

	var digits strings.Builder
	for _, r := range cleaned {
		if (r >= '0' && r <= '9') || r == 'X' {
			digits.WriteRune(r)
		}
	}
	s := digits.String()
	switch len(s) {
	case 10:
		return &s, nil
	case 13:
		return nil, &s
	default:
		return nil, nil
	}
}

func coverExtFromMediaType(mediaType, href string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	}

	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(href), "."))
	switch ext {
	case "jpeg", "jpg":
		return "jpg"
	case "png", "webp", "gif":
		return ext
	default:
		return "jpg"
	}
}

func ptrIfNonEmpty(s string) *string {
	trimmed := sanitizeText(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// sanitizeText removes NUL bytes and invalid UTF-8 sequences that PostgreSQL TEXT columns reject,
// then trims surrounding whitespace.
func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return strings.TrimSpace(s)
}

func sanitizeOptional(s *string) *string {
	if s == nil {
		return nil
	}
	return ptrIfNonEmpty(*s)
}

func sanitizeSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if cleaned := sanitizeText(item); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func sanitizeMetadata(meta *ExtractedMetadata, fallbackTitle string) {
	meta.Title = sanitizeText(meta.Title)
	if meta.Title == "" {
		meta.Title = sanitizeText(fallbackTitle)
	}
	if meta.Title == "" {
		meta.Title = "Untitled"
	}
	meta.Subtitle = sanitizeOptional(meta.Subtitle)
	meta.Description = sanitizeOptional(meta.Description)
	meta.Publisher = sanitizeOptional(meta.Publisher)
	meta.PublishedDate = sanitizeOptional(meta.PublishedDate)
	meta.Language = sanitizeOptional(meta.Language)
	meta.ISBN10 = sanitizeOptional(meta.ISBN10)
	meta.ISBN13 = sanitizeOptional(meta.ISBN13)
	meta.Authors = sanitizeSlice(meta.Authors)
	meta.Tags = sanitizeSlice(meta.Tags)
}
