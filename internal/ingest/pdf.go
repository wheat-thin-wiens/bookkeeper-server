package ingest

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	pdfapi "github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

const pdfCoverRenderTimeout = 15 * time.Second

var (
	pdfTitleRe  = regexp.MustCompile(`/Title\s*\(([^()]{1,300})\)`)
	pdfAuthorRe = regexp.MustCompile(`/Author\s*\(([^()]{1,200})\)`)
	pdfDateRe   = regexp.MustCompile(`^(?:D:)?(\d{4})-?(\d{2})?-?(\d{2})?`)
)

// extractPDFInfo extracts metadata and page count from a PDF without rendering a cover thumbnail.
// Metadata and page count use pdfcpu (pure Go), falling back to a lightweight Info scan on malformed PDFs.
func extractPDFInfo(ctx context.Context, filePath, filename string) ExtractedMetadata {
	meta := ExtractedMetadata{
		Title: fallbackTitleFromFilename(filename),
	}

	if err := extractPDFInfoWithPDFCPU(ctx, filePath, filename, &meta); err != nil {
		slog.Debug("pdfcpu info extraction fell back to lightweight scan",
			slog.String("filename", filename),
			slog.Any("error", err),
		)
		scanPDFInfoFallback(filePath, &meta)
	}

	return meta
}

// attachPDFCover renders page 1 via pdftoppm (poppler) when available and degrades gracefully if unavailable.
func attachPDFCover(ctx context.Context, filePath, filename string, meta *ExtractedMetadata) {
	if coverData, coverExt, err := renderPDFCover(ctx, filePath); err != nil {
		slog.Warn("pdf cover rendering skipped",
			slog.String("filename", filename),
			slog.Any("error", err),
		)
	} else if len(coverData) > 0 {
		meta.CoverData = coverData
		meta.CoverExt = coverExt
	}
}

func extractPDFInfoWithPDFCPU(ctx context.Context, filePath, filename string, meta *ExtractedMetadata) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed

	info, err := pdfapi.PDFInfo(ctx, f, filename, nil, false, conf)
	if err != nil {
		return err
	}

	if t := strings.TrimSpace(info.Title); t != "" {
		meta.Title = t
	}
	if authors := parsePDFAuthors(info.Author); len(authors) > 0 {
		meta.Authors = authors
	}
	if desc := ptrIfNonEmpty(info.Subject); desc != nil {
		meta.Description = desc
	}
	if tags := parsePDFKeywords(info.Keywords); len(tags) > 0 {
		meta.Tags = tags
	}
	if pubDate := parsePDFDate(info.CreationDate); pubDate != nil {
		meta.PublishedDate = pubDate
	}
	if info.PageCount > 0 {
		pc := int32(info.PageCount)
		meta.PageCount = &pc
	}

	return nil
}

func renderPDFCover(ctx context.Context, filePath string) ([]byte, string, error) {
	pdftoppmPath, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, "", err
	}

	tmpDir, err := os.MkdirTemp("", "bookkeeper-pdf-cover-*")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outPrefix := filepath.Join(tmpDir, "cover")
	renderCtx, cancel := context.WithTimeout(ctx, pdfCoverRenderTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		renderCtx,
		pdftoppmPath,
		"-jpeg",
		"-f", "1",
		"-l", "1",
		"-singlefile",
		"-scale-to", "600",
		filePath,
		outPrefix,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, "", &coverRenderError{err: err, stderr: strings.TrimSpace(string(output))}
	}

	coverFile := outPrefix + ".jpg"
	info, err := os.Stat(coverFile)
	if err != nil {
		return nil, "", err
	}
	if info.Size() == 0 || info.Size() > maxCoverBytes {
		return nil, "", nil
	}

	data, err := os.ReadFile(coverFile)
	if err != nil {
		return nil, "", err
	}
	return data, "jpg", nil
}

type coverRenderError struct {
	err    error
	stderr string
}

func (e *coverRenderError) Error() string {
	if e.stderr != "" {
		return e.err.Error() + ": " + e.stderr
	}
	return e.err.Error()
}

func (e *coverRenderError) Unwrap() error {
	return e.err
}

func parsePDFAuthors(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ";")
	authors := make([]string, 0, len(parts))
	for _, p := range parts {
		if name := strings.TrimSpace(p); name != "" {
			authors = append(authors, name)
		}
	}
	return authors
}

func parsePDFKeywords(raw []string) []string {
	seen := make(map[string]struct{})
	tags := make([]string, 0, len(raw))

	for _, entry := range raw {
		for _, part := range strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ';'
		}) {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			key := strings.ToLower(tag)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			tags = append(tags, tag)
		}
	}
	return tags
}

func parsePDFDate(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	// Standard PDF date string: D:YYYYMMDDHHmmSS...
	if m := pdfDateRe.FindStringSubmatch(raw); len(m) >= 2 {
		year := m[1]
		if len(m) >= 4 && m[2] != "" && m[3] != "" {
			formatted := year + "-" + m[2] + "-" + m[3]
			return &formatted
		}
		if len(m) >= 3 && m[2] != "" {
			formatted := year + "-" + m[2]
			return &formatted
		}
		return &year
	}

	return ptrIfNonEmpty(raw)
}

func scanPDFInfoFallback(filePath string, meta *ExtractedMetadata) {
	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return
	}

	const scanWindow int64 = 64 * 1024
	chunks := make([][]byte, 0, 2)

	head := make([]byte, min(info.Size(), scanWindow))
	if n, _ := f.ReadAt(head, 0); n > 0 {
		chunks = append(chunks, head[:n])
	}
	if info.Size() > scanWindow {
		tail := make([]byte, scanWindow)
		if n, _ := f.ReadAt(tail, info.Size()-scanWindow); n > 0 {
			chunks = append(chunks, tail[:n])
		}
	}

	for _, chunk := range chunks {
		if m := pdfTitleRe.FindSubmatch(chunk); len(m) == 2 {
			if title := cleanPDFString(string(m[1])); title != "" {
				meta.Title = title
			}
		}
		if len(meta.Authors) == 0 {
			if m := pdfAuthorRe.FindSubmatch(chunk); len(m) == 2 {
				if author := cleanPDFString(string(m[1])); author != "" {
					meta.Authors = []string{author}
				}
			}
		}
	}
}

func cleanPDFString(s string) string {
	// Skip UTF-16 BOM strings so we don't store garbled bytes.
	if strings.HasPrefix(s, "\xfe\xff") || strings.HasPrefix(s, "\xff\xfe") {
		return ""
	}
	return sanitizeText(s)
}
