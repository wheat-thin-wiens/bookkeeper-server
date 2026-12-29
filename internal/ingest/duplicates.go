package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/metadata"
)

const (
	// MatchReasonISBN13 indicates an existing library book matched by ISBN-13.
	MatchReasonISBN13 = "isbn_13"
	// MatchReasonISBN10 indicates an existing library book matched by ISBN-10.
	MatchReasonISBN10 = "isbn_10"
	// MatchReasonTitleAuthor indicates an existing library book matched by title and author.
	MatchReasonTitleAuthor = "title_author"
	// MatchReasonTitle indicates an existing library book matched by exact normalized title (when author info is missing on one side).
	MatchReasonTitle = "title"

	metadataDuplicateSearchTimeout = 5 * time.Second
	metadataDuplicateSearchLimit   = 5
)

// MetadataSearcher queries external metadata providers (satisfied by *metadata.Service).
type MetadataSearcher interface {
	Search(ctx context.Context, q metadata.Query) (metadata.SearchResult, error)
}

// DuplicateBookFinder queries existing library books matching candidate ISBNs or titles
// (satisfied by *catalog.Service).
type DuplicateBookFinder interface {
	FindCandidateBooks(ctx context.Context, q catalog.CandidateBookQuery) ([]catalog.Book, error)
}

// DuplicateMatch describes an existing library book that matched during ingest duplicate detection.
type DuplicateMatch struct {
	Book              catalog.Book         `json:"book"`
	MatchReason       string               `json:"match_reason"`
	MatchedSuggestion *metadata.Suggestion `json:"matched_suggestion,omitempty"`
}

// ExtractedMetadataSummary is a JSON-safe summary of metadata extracted from the uploaded file.
type ExtractedMetadataSummary struct {
	Title   string   `json:"title"`
	Authors []string `json:"authors"`
	ISBN10  *string  `json:"isbn_10,omitempty"`
	ISBN13  *string  `json:"isbn_13,omitempty"`
}

// PotentialDuplicateError is returned when metadata-based duplicate detection finds one or more
// matching books already in the library and the caller has not forced upload.
type PotentialDuplicateError struct {
	Matches           []DuplicateMatch         `json:"matches"`
	ExtractedMetadata ExtractedMetadataSummary `json:"extracted_metadata"`
}

func (e *PotentialDuplicateError) Error() string {
	return fmt.Sprintf("ingest: potential duplicate book detected (%d match(es))", len(e.Matches))
}

func summarizeExtractedMetadata(meta ExtractedMetadata) ExtractedMetadataSummary {
	authors := make([]string, len(meta.Authors))
	copy(authors, meta.Authors)
	return ExtractedMetadataSummary{
		Title:   meta.Title,
		Authors: authors,
		ISBN10:  meta.ISBN10,
		ISBN13:  meta.ISBN13,
	}
}

type duplicateCandidate struct {
	title      string
	authors    []string
	isbn10     string
	isbn13     string
	suggestion *metadata.Suggestion
}

func (s *Service) detectMetadataDuplicates(ctx context.Context, meta ExtractedMetadata) ([]DuplicateMatch, error) {
	finder, ok := s.catalog.(DuplicateBookFinder)
	if !ok {
		return nil, nil
	}

	candidates := make([]duplicateCandidate, 0, 1+metadataDuplicateSearchLimit*2)
	candidates = append(candidates, duplicateCandidate{
		title:   meta.Title,
		authors: meta.Authors,
		isbn10:  normalizeISBNPtr(meta.ISBN10, 10),
		isbn13:  normalizeISBNPtr(meta.ISBN13, 13),
	})

	if s.metadata != nil {
		suggestions := s.searchExternalSuggestions(ctx, meta)
		for i := range suggestions {
			sug := suggestions[i]
			candidates = append(candidates, duplicateCandidate{
				title:      sug.Title,
				authors:    sug.Authors,
				isbn10:     normalizeISBNPtr(sug.ISBN10, 10),
				isbn13:     normalizeISBNPtr(sug.ISBN13, 13),
				suggestion: &sug,
			})
		}
	}

	query := buildCandidateBookQuery(candidates)
	if len(query.ISBN10s) == 0 && len(query.ISBN13s) == 0 && len(query.NormalizedTitles) == 0 {
		return nil, nil
	}

	existingBooks, err := finder.FindCandidateBooks(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("ingest: lookup duplicate candidates: %w", err)
	}
	if len(existingBooks) == 0 {
		return nil, nil
	}

	return matchCandidatesAgainstBooks(candidates, existingBooks), nil
}

func (s *Service) searchExternalSuggestions(ctx context.Context, meta ExtractedMetadata) []metadata.Suggestion {
	queries := buildMetadataSearchQueries(meta)
	if len(queries) == 0 {
		return nil
	}

	searchCtx, cancel := context.WithTimeout(ctx, metadataDuplicateSearchTimeout)
	defer cancel()

	for _, q := range queries {
		if searchCtx.Err() != nil {
			break
		}
		res, err := s.metadata.Search(searchCtx, q)
		if err != nil {
			s.log().WarnContext(ctx, "metadata duplicate search failed; continuing with local matching",
				slog.String("title", q.Title),
				slog.String("author", q.Author),
				slog.String("isbn", q.ISBN),
				slog.Any("error", err),
			)
			continue
		}
		if len(res.Warnings) > 0 {
			s.log().DebugContext(ctx, "metadata duplicate search completed with provider warnings",
				slog.Any("warnings", res.Warnings),
			)
		}
		if len(res.Items) > 0 {
			return res.Items
		}
	}

	return nil
}

func buildMetadataSearchQueries(meta ExtractedMetadata) []metadata.Query {
	var isbn string
	if v := normalizeISBNPtr(meta.ISBN13, 13); v != "" {
		isbn = v
	} else if v := normalizeISBNPtr(meta.ISBN10, 10); v != "" {
		isbn = v
	}

	title := strings.TrimSpace(meta.Title)
	if strings.EqualFold(title, "untitled") {
		title = ""
	}

	var author string
	if len(meta.Authors) > 0 {
		author = strings.TrimSpace(meta.Authors[0])
	}

	queries := make([]metadata.Query, 0, 3)
	if isbn != "" {
		queries = append(queries, metadata.Query{
			ISBN:  isbn,
			Limit: metadataDuplicateSearchLimit,
		})
	}
	if title != "" && author != "" {
		queries = append(queries, metadata.Query{
			Title:  title,
			Author: author,
			Limit:  metadataDuplicateSearchLimit,
		})
	}
	if title != "" {
		queries = append(queries, metadata.Query{
			Title: title,
			Limit: metadataDuplicateSearchLimit,
		})
	} else if isbn == "" && author != "" {
		queries = append(queries, metadata.Query{
			Author: author,
			Limit:  metadataDuplicateSearchLimit,
		})
	}

	return queries
}

func buildCandidateBookQuery(candidates []duplicateCandidate) catalog.CandidateBookQuery {
	isbn10Seen := make(map[string]struct{})
	isbn13Seen := make(map[string]struct{})
	titleSeen := make(map[string]struct{})

	q := catalog.CandidateBookQuery{
		ISBN10s:          []string{},
		ISBN13s:          []string{},
		NormalizedTitles: []string{},
	}

	addTitle := func(t string) {
		if t == "" || t == "untitled" {
			return
		}
		if _, ok := titleSeen[t]; ok {
			return
		}
		titleSeen[t] = struct{}{}
		q.NormalizedTitles = append(q.NormalizedTitles, t)
	}

	for _, c := range candidates {
		if c.isbn10 != "" {
			if _, ok := isbn10Seen[c.isbn10]; !ok {
				isbn10Seen[c.isbn10] = struct{}{}
				q.ISBN10s = append(q.ISBN10s, c.isbn10)
			}
		}
		if c.isbn13 != "" {
			if _, ok := isbn13Seen[c.isbn13]; !ok {
				isbn13Seen[c.isbn13] = struct{}{}
				q.ISBN13s = append(q.ISBN13s, c.isbn13)
			}
		}
		exactKeys, baseKey := normalizedTitleKeys(c.title)
		for _, k := range exactKeys {
			addTitle(k)
		}
		addTitle(baseKey)
	}

	return q
}

func matchCandidatesAgainstBooks(candidates []duplicateCandidate, existingBooks []catalog.Book) []DuplicateMatch {
	bestByBook := make(map[uuid.UUID]DuplicateMatch)

	for _, book := range existingBooks {
		bookISBN10 := normalizeISBNPtr(book.ISBN10, 10)
		bookISBN13 := normalizeISBNPtr(book.ISBN13, 13)
		bookExactTitles, bookBaseTitle := normalizedBookTitleKeys(book)
		bookAuthors := make([]string, 0, len(book.Authors))
		for _, a := range book.Authors {
			if name := strings.TrimSpace(a.Name); name != "" {
				bookAuthors = append(bookAuthors, name)
			}
		}

		for _, cand := range candidates {
			reason := matchReasonForCandidate(cand, bookISBN10, bookISBN13, bookExactTitles, bookBaseTitle, bookAuthors)
			if reason == "" {
				continue
			}

			candMatch := DuplicateMatch{
				Book:              book,
				MatchReason:       reason,
				MatchedSuggestion: cand.suggestion,
			}

			prev, exists := bestByBook[book.ID]
			if !exists || shouldReplaceMatch(prev, candMatch) {
				bestByBook[book.ID] = candMatch
			}
		}
	}

	if len(bestByBook) == 0 {
		return nil
	}

	matches := make([]DuplicateMatch, 0, len(bestByBook))
	for _, m := range bestByBook {
		matches = append(matches, m)
	}

	sort.Slice(matches, func(i, j int) bool {
		pi := matchReasonPriority(matches[i].MatchReason)
		pj := matchReasonPriority(matches[j].MatchReason)
		if pi != pj {
			return pi > pj
		}
		if matches[i].Book.SortTitle != matches[j].Book.SortTitle {
			return matches[i].Book.SortTitle < matches[j].Book.SortTitle
		}
		return matches[i].Book.ID.String() < matches[j].Book.ID.String()
	})

	return matches
}

func matchReasonForCandidate(
	cand duplicateCandidate,
	bookISBN10, bookISBN13 string,
	bookExactTitles []string,
	bookBaseTitle string,
	bookAuthors []string,
) string {
	if cand.isbn13 != "" && bookISBN13 != "" && cand.isbn13 == bookISBN13 {
		return MatchReasonISBN13
	}
	if cand.isbn10 != "" && bookISBN10 != "" && cand.isbn10 == bookISBN10 {
		return MatchReasonISBN10
	}

	candExactTitles, candBaseTitle := normalizedTitleKeys(cand.title)
	if len(candExactTitles) == 0 {
		return ""
	}
	if len(candExactTitles) == 1 && candExactTitles[0] == "untitled" {
		return ""
	}

	exactMatch := anyStringOverlap(candExactTitles, bookExactTitles)
	baseMatch := exactMatch ||
		(candBaseTitle != "" && (containsString(bookExactTitles, candBaseTitle) || (bookBaseTitle != "" && candBaseTitle == bookBaseTitle))) ||
		(bookBaseTitle != "" && containsString(candExactTitles, bookBaseTitle))

	if !baseMatch {
		return ""
	}

	if len(cand.authors) > 0 && len(bookAuthors) > 0 {
		if authorsOverlap(cand.authors, bookAuthors) {
			return MatchReasonTitleAuthor
		}
		return ""
	}

	if exactMatch {
		return MatchReasonTitle
	}
	return ""
}

func matchReasonPriority(reason string) int {
	switch reason {
	case MatchReasonISBN13:
		return 4
	case MatchReasonISBN10:
		return 3
	case MatchReasonTitleAuthor:
		return 2
	case MatchReasonTitle:
		return 1
	default:
		return 0
	}
}

func shouldReplaceMatch(prev, next DuplicateMatch) bool {
	pp := matchReasonPriority(prev.MatchReason)
	np := matchReasonPriority(next.MatchReason)
	if np != pp {
		return np > pp
	}
	// On equal strength, prefer preserving external suggestion attribution when available.
	return prev.MatchedSuggestion == nil && next.MatchedSuggestion != nil
}

func normalizeISBNPtr(raw *string, wantLen int) string {
	if raw == nil {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(*raw) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) != wantLen {
		return ""
	}
	return s
}

func normalizeTitle(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	prevSpace := true
	for _, r := range strings.ToLower(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func normalizedTitleKeys(rawTitle string) (exact []string, base string) {
	full := normalizeTitle(rawTitle)
	sorted := normalizeTitle(catalog.SortTitle(rawTitle))

	if full != "" {
		exact = append(exact, full)
	}
	if sorted != "" && sorted != full {
		exact = append(exact, sorted)
	}

	sortSrc := catalog.SortTitle(rawTitle)
	if idx := strings.IndexByte(sortSrc, ':'); idx > 0 {
		if b := normalizeTitle(sortSrc[:idx]); b != "" && !containsString(exact, b) {
			base = b
		}
	}
	return exact, base
}

func normalizedBookTitleKeys(book catalog.Book) (exact []string, base string) {
	full := normalizeTitle(book.Title)
	sorted := normalizeTitle(book.SortTitle)
	if sorted == "" {
		sorted = normalizeTitle(catalog.SortTitle(book.Title))
	}

	if full != "" {
		exact = append(exact, full)
	}
	if sorted != "" && sorted != full {
		exact = append(exact, sorted)
	}

	sortSrc := book.SortTitle
	if strings.TrimSpace(sortSrc) == "" {
		sortSrc = catalog.SortTitle(book.Title)
	}
	if idx := strings.IndexByte(sortSrc, ':'); idx > 0 {
		if b := normalizeTitle(sortSrc[:idx]); b != "" && !containsString(exact, b) {
			base = b
		}
	}
	return exact, base
}

func authorsOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if authorNamesMatch(x, y) {
				return true
			}
		}
	}
	return false
}

func authorNamesMatch(a, b string) bool {
	ta := normalizeAuthorTokens(a)
	tb := normalizeAuthorTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}

	if strings.Join(ta, " ") == strings.Join(tb, " ") {
		return true
	}

	if len(ta) >= 2 && len(tb) >= 2 {
		// Last name must match, and first name (or initial) must match.
		if ta[len(ta)-1] != tb[len(tb)-1] {
			return false
		}
		return firstTokenMatches(ta[0], tb[0])
	}

	return false
}

func firstTokenMatches(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) == 1 && strings.HasPrefix(b, a) {
		return true
	}
	if len(b) == 1 && strings.HasPrefix(a, b) {
		return true
	}
	return false
}

func normalizeAuthorTokens(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	// Convert "Last, First" into "First Last".
	if idx := strings.IndexByte(s, ','); idx > 0 {
		last := strings.TrimSpace(s[:idx])
		first := strings.TrimSpace(s[idx+1:])
		if first != "" && last != "" {
			s = first + " " + last
		}
	}
	normalized := normalizeTitle(s)
	if normalized == "" {
		return nil
	}
	return strings.Fields(normalized)
}

func anyStringOverlap(a, b []string) bool {
	for _, x := range a {
		if containsString(b, x) {
			return true
		}
	}
	return false
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
