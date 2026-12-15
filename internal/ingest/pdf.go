package ingest

import (
	"os"
	"regexp"
	"strings"
)

var (
	pdfTitleRe  = regexp.MustCompile(`/Title\s*\(([^()]{1,300})\)`)
	pdfAuthorRe = regexp.MustCompile(`/Author\s*\(([^()]{1,200})\)`)
)

// extractPDFMetadata performs lightweight pure-Go Info dictionary extraction,
// falling back to the sanitized filename when no embedded metadata is found.
func extractPDFMetadata(filePath, filename string) ExtractedMetadata {
	meta := ExtractedMetadata{
		Title: fallbackTitleFromFilename(filename),
	}

	// Scan the head and tail of the PDF where Info dictionaries typically live.
	f, err := os.Open(filePath)
	if err != nil {
		return meta
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return meta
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

	return meta
}

func cleanPDFString(s string) string {
	// Skip UTF-16 BOM strings for now so we don't store garbled bytes.
	if strings.HasPrefix(s, "\xfe\xff") || strings.HasPrefix(s, "\xff\xfe") {
		return ""
	}
	return strings.TrimSpace(s)
}
