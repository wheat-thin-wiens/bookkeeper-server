package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	pdfapi "github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

const pdfTextTimeout = 10 * time.Second

// NormalizedRect is a 0..1 page-relative rectangle with top-left origin.
type NormalizedRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// PDFHighlight represents an embedded /Highlight annotation extracted from a PDF file.
type PDFHighlight struct {
	Page        int32
	Rects       []NormalizedRect
	Quote       *string
	Note        *string
	Color       string
	ExternalRef string
}

// ExtractPDFHighlights scans a PDF stream for embedded /Highlight annotations without mutating the PDF.
func ExtractPDFHighlights(ctx context.Context, rs io.ReadSeeker) ([]PDFHighlight, error) {
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed

	pdfCtx, err := pdfapi.ReadContext(ctx, rs, conf)
	if err != nil {
		return nil, fmt.Errorf("ingest: read pdf context: %w", err)
	}
	if err := pdfCtx.EnsurePageCount(); err != nil {
		return nil, fmt.Errorf("ingest: ensure page count: %w", err)
	}

	var highlights []PDFHighlight
	xrt := pdfCtx.XRefTable

	for pageNr := 1; pageNr <= pdfCtx.PageCount; pageNr++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		pageDict, _, inhPAttrs, err := xrt.PageDict(ctx, pageNr, false)
		if err != nil || pageDict == nil {
			continue
		}

		annotsObj, found := pageDict.Find("Annots")
		if !found || annotsObj == nil {
			continue
		}
		annotsArr, err := xrt.DereferenceArray(annotsObj)
		if err != nil || len(annotsArr) == 0 {
			continue
		}

		pageBox := effectivePageBox(inhPAttrs)
		if pageBox == nil || pageBox.Width() <= 0 || pageBox.Height() <= 0 {
			continue
		}
		rotate := 0
		if inhPAttrs != nil {
			rotate = ((inhPAttrs.Rotate % 360) + 360) % 360
		}

		for _, item := range annotsArr {
			annotDict, err := xrt.DereferenceDict(item)
			if err != nil || annotDict == nil {
				continue
			}

			subtype := annotDict.NameEntry("Subtype")
			if subtype == nil || *subtype != "Highlight" {
				continue
			}

			rects := extractHighlightRects(xrt, annotDict, pageBox, rotate)
			if len(rects) == 0 {
				continue
			}

			note := extractAnnotString(xrt, annotDict, "Contents")
			color := extractAnnotColor(xrt, annotDict)

			highlights = append(highlights, PDFHighlight{
				Page:        int32(pageNr),
				Rects:       rects,
				Note:        note,
				Color:       color,
				ExternalRef: computeHighlightRef(pageNr, rects),
			})
		}
	}

	if len(highlights) > 0 {
		if f, ok := rs.(*os.File); ok {
			populateHighlightQuotes(ctx, f.Name(), highlights)
		}
	}

	return highlights, nil
}

// CountPDFHighlights counts embedded /Highlight annotations in a PDF without invoking pdftotext.
func CountPDFHighlights(ctx context.Context, rs io.ReadSeeker) int {
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed

	pdfCtx, err := pdfapi.ReadContext(ctx, rs, conf)
	if err != nil {
		return 0
	}
	if err := pdfCtx.EnsurePageCount(); err != nil {
		return 0
	}

	count := 0
	xrt := pdfCtx.XRefTable
	for pageNr := 1; pageNr <= pdfCtx.PageCount; pageNr++ {
		if ctx.Err() != nil {
			break
		}
		pageDict, _, _, err := xrt.PageDict(ctx, pageNr, false)
		if err != nil || pageDict == nil {
			continue
		}
		annotsObj, found := pageDict.Find("Annots")
		if !found || annotsObj == nil {
			continue
		}
		arr, err := xrt.DereferenceArray(annotsObj)
		if err != nil {
			continue
		}
		for _, item := range arr {
			d, err := xrt.DereferenceDict(item)
			if err != nil || d == nil {
				continue
			}
			if st := d.NameEntry("Subtype"); st != nil && *st == "Highlight" {
				count++
			}
		}
	}
	return count
}

// StripPDFAnnotations writes a clean copy of the PDF to w with all highlights and markup/user
// annotations removed while preserving navigation /Link annotations. The source PDF is never mutated.
func StripPDFAnnotations(ctx context.Context, rs io.ReadSeeker, w io.Writer) error {
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed

	pdfCtx, err := pdfapi.ReadContext(ctx, rs, conf)
	if err != nil {
		return fmt.Errorf("ingest: read pdf for cleaning: %w", err)
	}
	if err := pdfCtx.EnsurePageCount(); err != nil {
		return fmt.Errorf("ingest: ensure page count for cleaning: %w", err)
	}

	xrt := pdfCtx.XRefTable
	for pageNr := 1; pageNr <= pdfCtx.PageCount; pageNr++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		pageDict, _, _, err := xrt.PageDict(ctx, pageNr, false)
		if err != nil || pageDict == nil {
			continue
		}

		annotsObj, found := pageDict.Find("Annots")
		if !found || annotsObj == nil {
			continue
		}
		arr, err := xrt.DereferenceArray(annotsObj)
		if err != nil {
			continue
		}

		kept := make(types.Array, 0, len(arr))
		for _, item := range arr {
			d, err := xrt.DereferenceDict(item)
			if err != nil || d == nil {
				continue
			}
			// Preserve internal/external navigation links; strip highlights and all other annotations.
			if st := d.NameEntry("Subtype"); st != nil && *st == "Link" {
				kept = append(kept, item)
			}
		}

		if len(kept) == 0 {
			delete(pageDict, "Annots")
		} else {
			pageDict["Annots"] = kept
		}
	}

	if err := pdfapi.WriteContext(ctx, pdfCtx, w); err != nil {
		return fmt.Errorf("ingest: write cleaned pdf: %w", err)
	}
	return nil
}

type bboxWord struct {
	xMin float64
	yMin float64
	xMax float64
	yMax float64
	text string
}

func populateHighlightQuotes(ctx context.Context, pdfPath string, highlights []PDFHighlight) {
	pdftotextPath, err := exec.LookPath("pdftotext")
	if err != nil {
		return
	}

	// Group highlight indices by page so pdftotext runs at most once per highlighted page.
	byPage := make(map[int32][]int)
	for i, h := range highlights {
		byPage[h.Page] = append(byPage[h.Page], i)
	}

	for page, indices := range byPage {
		words, pageW, pageH, err := extractPageBBoxWords(ctx, pdftotextPath, pdfPath, page)
		if err != nil || pageW <= 0 || pageH <= 0 || len(words) == 0 {
			continue
		}

		for _, idx := range indices {
			h := &highlights[idx]
			if quote := matchWordsInRects(words, pageW, pageH, h.Rects); quote != "" {
				h.Quote = &quote
			}
		}
	}
}

func extractPageBBoxWords(ctx context.Context, pdftotextPath, pdfPath string, page int32) ([]bboxWord, float64, float64, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, pdfTextTimeout)
	defer cancel()

	pageStr := strconv.Itoa(int(page))
	cmd := exec.CommandContext(cmdCtx, pdftotextPath, "-bbox", "-f", pageStr, "-l", pageStr, pdfPath, "-")
	out, err := cmd.Output()
	if err != nil {
		return nil, 0, 0, err
	}

	dec := xml.NewDecoder(bytes.NewReader(out))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity

	var (
		pageW float64
		pageH float64
		words []bboxWord
	)

	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return words, pageW, pageH, nil
		}

		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}

		switch start.Name.Local {
		case "page":
			for _, a := range start.Attr {
				switch a.Name.Local {
				case "width":
					pageW, _ = strconv.ParseFloat(a.Value, 64)
				case "height":
					pageH, _ = strconv.ParseFloat(a.Value, 64)
				}
			}
		case "word":
			var w bboxWord
			for _, a := range start.Attr {
				switch a.Name.Local {
				case "xMin":
					w.xMin, _ = strconv.ParseFloat(a.Value, 64)
				case "yMin":
					w.yMin, _ = strconv.ParseFloat(a.Value, 64)
				case "xMax":
					w.xMax, _ = strconv.ParseFloat(a.Value, 64)
				case "yMax":
					w.yMax, _ = strconv.ParseFloat(a.Value, 64)
				}
			}
			var text string
			if err := dec.DecodeElement(&text, &start); err == nil {
				w.text = strings.TrimSpace(text)
				if w.text != "" {
					words = append(words, w)
				}
			}
		}
	}

	return words, pageW, pageH, nil
}

func matchWordsInRects(words []bboxWord, pageW, pageH float64, rects []NormalizedRect) string {
	const tol = 0.004
	matched := make([]string, 0, 16)

	for _, w := range words {
		cx := ((w.xMin + w.xMax) / 2.0) / pageW
		cy := ((w.yMin + w.yMax) / 2.0) / pageH

		for _, r := range rects {
			if cx >= r.X-tol && cx <= r.X+r.Width+tol && cy >= r.Y-tol && cy <= r.Y+r.Height+tol {
				matched = append(matched, w.text)
				break
			}
		}
	}

	return strings.TrimSpace(strings.Join(matched, " "))
}

func effectivePageBox(attrs *model.InheritedPageAttrs) *types.Rectangle {
	if attrs == nil {
		return nil
	}
	if attrs.CropBox != nil && attrs.CropBox.Width() > 0 && attrs.CropBox.Height() > 0 {
		return attrs.CropBox
	}
	return attrs.MediaBox
}

func extractHighlightRects(xrt *model.XRefTable, d types.Dict, box *types.Rectangle, rotate int) []NormalizedRect {
	// Prefer QuadPoints (exact line-by-line highlight quads: 8 numbers per quad).
	if qpObj, ok := d.Find("QuadPoints"); ok && qpObj != nil {
		if arr, err := xrt.DereferenceArray(qpObj); err == nil && len(arr) >= 8 {
			nums := arrayToFloats(arr)
			quadCount := len(nums) / 8
			rects := make([]NormalizedRect, 0, quadCount)
			for i := 0; i < quadCount; i++ {
				base := i * 8
				xs := []float64{nums[base], nums[base+2], nums[base+4], nums[base+6]}
				ys := []float64{nums[base+1], nums[base+3], nums[base+5], nums[base+7]}
				minX, maxX := minMax(xs)
				minY, maxY := minMax(ys)
				if nr, ok := normalizePDFRect(minX, minY, maxX, maxY, box, rotate); ok {
					rects = append(rects, nr)
				}
			}
			if len(rects) > 0 {
				return rects
			}
		}
	}

	// Fallback to bounding /Rect [llx, lly, urx, ury].
	if rectObj, ok := d.Find("Rect"); ok && rectObj != nil {
		if arr, err := xrt.DereferenceArray(rectObj); err == nil && len(arr) >= 4 {
			nums := arrayToFloats(arr)
			if len(nums) >= 4 {
				minX, maxX := min(nums[0], nums[2]), max(nums[0], nums[2])
				minY, maxY := min(nums[1], nums[3]), max(nums[1], nums[3])
				if nr, ok := normalizePDFRect(minX, minY, maxX, maxY, box, rotate); ok {
					return []NormalizedRect{nr}
				}
			}
		}
	}

	return nil
}

func normalizePDFRect(minX, minY, maxX, maxY float64, box *types.Rectangle, rotate int) (NormalizedRect, bool) {
	w := box.Width()
	h := box.Height()
	if w <= 0 || h <= 0 {
		return NormalizedRect{}, false
	}

	// Convert PDF bottom-left coordinates into normalized top-left (0..1) coordinates.
	nx1 := clamp01((minX - box.LL.X) / w)
	nx2 := clamp01((maxX - box.LL.X) / w)
	ny1 := clamp01(1.0 - (maxY-box.LL.Y)/h)
	ny2 := clamp01(1.0 - (minY-box.LL.Y)/h)

	// Apply page rotation so coordinates match the rendered viewer orientation.
	var x, y, rw, rh float64
	switch rotate {
	case 90:
		x, y = 1.0-ny2, nx1
		rw, rh = ny2-ny1, nx2-nx1
	case 180:
		x, y = 1.0-nx2, 1.0-ny2
		rw, rh = nx2-nx1, ny2-ny1
	case 270:
		x, y = ny1, 1.0-nx2
		rw, rh = ny2-ny1, nx2-nx1
	default:
		x, y = nx1, ny1
		rw, rh = nx2-nx1, ny2-ny1
	}

	if rw <= 0.0005 || rh <= 0.0005 {
		return NormalizedRect{}, false
	}
	return NormalizedRect{
		X:      round4(x),
		Y:      round4(y),
		Width:  round4(rw),
		Height: round4(rh),
	}, true
}

func extractAnnotString(xrt *model.XRefTable, d types.Dict, key string) *string {
	obj, ok := d.Find(key)
	if !ok || obj == nil {
		return nil
	}
	deref, err := xrt.Dereference(obj)
	if err != nil || deref == nil {
		return nil
	}
	var raw string
	switch v := deref.(type) {
	case types.StringLiteral:
		s, err := types.StringLiteralToString(v)
		if err != nil {
			return nil
		}
		raw = s
	case types.HexLiteral:
		s, err := types.HexLiteralToString(v)
		if err != nil {
			return nil
		}
		raw = s
	default:
		return nil
	}
	return ptrIfNonEmpty(raw)
}

func extractAnnotColor(xrt *model.XRefTable, d types.Dict) string {
	obj, ok := d.Find("C")
	if !ok || obj == nil {
		return "yellow"
	}
	arr, err := xrt.DereferenceArray(obj)
	if err != nil {
		return "yellow"
	}
	nums := arrayToFloats(arr)
	if len(nums) != 3 {
		return "yellow"
	}
	r, g, b := nums[0], nums[1], nums[2]
	switch {
	case b > r && b > g:
		return "blue"
	case g > r && g >= b:
		return "green"
	case r > 0.7 && g < 0.5 && b > 0.4:
		return "pink"
	case r > 0.8 && g > 0.3 && g < 0.7 && b < 0.3:
		return "orange"
	default:
		return "yellow"
	}
}

func computeHighlightRef(page int, rects []NormalizedRect) string {
	var sb strings.Builder
	_, _ = fmt.Fprintf(&sb, "p%d:", page)
	for _, r := range rects {
		_, _ = fmt.Fprintf(&sb, "%.3f,%.3f,%.3f,%.3f;", r.X, r.Y, r.Width, r.Height)
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return "pdf:" + hex.EncodeToString(sum[:12])
}

func arrayToFloats(arr types.Array) []float64 {
	out := make([]float64, 0, len(arr))
	for _, el := range arr {
		switch v := el.(type) {
		case types.Float:
			out = append(out, float64(v))
		case types.Integer:
			out = append(out, float64(v))
		}
	}
	return out
}

func minMax(vals []float64) (float64, float64) {
	lo, hi := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return lo, hi
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
