package metadata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const MaxCoverBytes = 10 << 20 // 10 MiB

var (
	// ErrInvalidCoverURL is returned when a cover URL is missing or uses a disallowed scheme.
	ErrInvalidCoverURL = errors.New("metadata: cover_url must be a valid http or https URL")
	// ErrInvalidCoverImage is returned when fetched or uploaded cover bytes are not a supported image.
	ErrInvalidCoverImage = errors.New("metadata: cover must be a JPEG, PNG, WebP, or GIF image (max 10 MiB)")
)

// FetchCover downloads a cover image from an external http/https URL, validates its image type
// and size limit, and returns the image bytes and normalized file extension.
func (s *Service) FetchCover(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", ErrInvalidCoverURL
	}

	fetchCtx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", ErrInvalidCoverURL
	}
	req.Header.Set("User-Agent", openLibraryUserAgent)

	client := &http.Client{Timeout: providerTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("metadata: fetch cover: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("metadata: cover URL returned status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxCoverBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("metadata: read cover: %w", err)
	}
	if len(data) == 0 || len(data) > MaxCoverBytes {
		return nil, "", ErrInvalidCoverImage
	}

	ext, err := DetectImageExt(data)
	if err != nil {
		return nil, "", err
	}
	return data, ext, nil
}

// DetectImageExt validates image bytes via magic headers and returns a normalized extension.
func DetectImageExt(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxCoverBytes {
		return "", ErrInvalidCoverImage
	}
	switch http.DetectContentType(data) {
	case "image/jpeg":
		return "jpg", nil
	case "image/png":
		return "png", nil
	case "image/webp":
		return "webp", nil
	case "image/gif":
		return "gif", nil
	default:
		return "", ErrInvalidCoverImage
	}
}
