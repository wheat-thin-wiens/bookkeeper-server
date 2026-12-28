package ingest

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"testing"

	pdfapi "github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func buildHighlightedTestPDF(t *testing.T) []byte {
	t.Helper()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := make([]int, 0, 6)
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		_, _ = fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	// Page is 200x400; highlight is at x=[20..120] (0.1..0.6), y=[300..340] (top-left y=0.15..0.25)
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 400] /Annots [4 0 R 5 0 R] >>`)
	writeObj(4, `<< /Type /Annot /Subtype /Highlight /Rect [20 300 120 340] /QuadPoints [20 340 120 340 20 300 120 300] /C [0.2 0.4 0.9] /Contents (Important theorem) >>`)
	writeObj(5, `<< /Type /Annot /Subtype /Link /Rect [0 0 10 10] >>`)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n", len(offsets)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)

	return buf.Bytes()
}

func TestExtractPDFHighlights(t *testing.T) {
	pdfBytes := buildHighlightedTestPDF(t)

	highlights, err := ExtractPDFHighlights(context.Background(), bytes.NewReader(pdfBytes))
	if err != nil {
		t.Fatalf("ExtractPDFHighlights() error = %v", err)
	}
	if len(highlights) != 1 {
		t.Fatalf("got %d highlights, want 1", len(highlights))
	}

	h := highlights[0]
	if h.Page != 1 {
		t.Errorf("Page = %d, want 1", h.Page)
	}
	if h.Color != "blue" {
		t.Errorf("Color = %q, want blue", h.Color)
	}
	if h.Note == nil || *h.Note != "Important theorem" {
		t.Errorf("Note = %v, want Important theorem", h.Note)
	}
	if h.ExternalRef == "" {
		t.Errorf("ExternalRef is empty")
	}
	if len(h.Rects) != 1 {
		t.Fatalf("got %d rects, want 1", len(h.Rects))
	}

	r := h.Rects[0]
	assertClose := func(name string, got, want float64) {
		if math.Abs(got-want) > 0.001 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	assertClose("X", r.X, 0.1)
	assertClose("Y", r.Y, 0.15)
	assertClose("Width", r.Width, 0.5)
	assertClose("Height", r.Height, 0.1)
}

func TestMatchWordsInRects(t *testing.T) {
	words := []bboxWord{
		{xMin: 50, yMin: 100, xMax: 90, yMax: 120, text: "Outside"},
		{xMin: 100, yMin: 100, xMax: 150, yMax: 120, text: "Hello"},
		{xMin: 160, yMin: 100, xMax: 210, yMax: 120, text: "world"},
		{xMin: 220, yMin: 100, xMax: 270, yMax: 120, text: "later"},
	}
	rects := []NormalizedRect{
		{X: 0.19, Y: 0.09, Width: 0.24, Height: 0.04}, // covers x=[95..215], y=[90..130] on 500x1000 page
	}

	got := matchWordsInRects(words, 500, 1000, rects)
	if got != "Hello world" {
		t.Errorf("matchWordsInRects() = %q, want %q", got, "Hello world")
	}
}

func TestStripPDFAnnotations(t *testing.T) {
	pdfBytes := buildHighlightedTestPDF(t)

	if count := CountPDFHighlights(context.Background(), bytes.NewReader(pdfBytes)); count != 1 {
		t.Fatalf("CountPDFHighlights(before) = %d, want 1", count)
	}

	var cleaned bytes.Buffer
	if err := StripPDFAnnotations(context.Background(), bytes.NewReader(pdfBytes), &cleaned); err != nil {
		t.Fatalf("StripPDFAnnotations() error = %v", err)
	}

	// Highlight must be gone
	if count := CountPDFHighlights(context.Background(), bytes.NewReader(cleaned.Bytes())); count != 0 {
		t.Errorf("CountPDFHighlights(after) = %d, want 0", count)
	}

	// Navigation /Link annotation must still be preserved when parsed back by pdfcpu
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	pdfCtx, err := pdfapi.ReadContext(context.Background(), bytes.NewReader(cleaned.Bytes()), conf)
	if err != nil {
		t.Fatalf("ReadContext(cleaned): %v", err)
	}
	if err := pdfCtx.EnsurePageCount(); err != nil {
		t.Fatalf("EnsurePageCount(cleaned): %v", err)
	}
	pd, _, _, err := pdfCtx.PageDict(context.Background(), 1, false)
	if err != nil {
		t.Fatalf("PageDict(cleaned): %v", err)
	}
	annObj, ok := pd.Find("Annots")
	if !ok {
		t.Fatalf("expected /Annots with preserved /Link to exist")
	}
	arr, err := pdfCtx.DereferenceArray(annObj)
	if err != nil || len(arr) != 1 {
		t.Fatalf("cleaned /Annots = (%d, %v), want 1 (/Link)", len(arr), err)
	}
	d, err := pdfCtx.DereferenceDict(arr[0])
	if err != nil || d.NameEntry("Subtype") == nil || *d.NameEntry("Subtype") != "Link" {
		t.Errorf("remaining annotation subtype = %v, want Link", d)
	}
}
