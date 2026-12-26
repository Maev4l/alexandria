package services

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/corpix/uarand"
	"github.com/rs/zerolog/log"
)

// pictureTimeout covers the whole download: redirects, headers and body. It is longer than the time the
// lookup gives a cover source to answer, so that a cover shown to the reader is not lost when the book
// is saved, and short enough to leave the save well within API Gateway's 30 s.
const pictureTimeout = 10 * time.Second

func fetchPicture(targetURL string) ([]byte, error) {
	httpClient := &http.Client{Timeout: pictureTimeout}
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		// The address is typed by the user: when it does not parse, req is nil and must not be used
		log.Warn().Str("url", targetURL).Msgf("Invalid picture address: %s", err.Error())
		return nil, err
	}
	// Don't set Accept-Encoding manually - Go's http.Client handles gzip/deflate
	// automatically and decompresses the response transparently
	req.Header.Set("User-Agent", uarand.GetRandom())
	resp, err := httpClient.Do(req)

	if err != nil {
		log.Error().Str("url", targetURL).Msgf("Failed to fetch picture: %s", err.Error())
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	// Check for successful HTTP status (2xx)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Warn().Str("url", targetURL).Int("status", resp.StatusCode).Msg("Picture fetch returned non-2xx status")
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	// Validate content type is an image (some servers don't set this correctly, so be lenient)
	contentType := resp.Header.Get("Content-Type")
	if contentType != "" && !strings.HasPrefix(contentType, "image/") && !strings.HasPrefix(contentType, "application/octet-stream") {
		log.Warn().Str("url", targetURL).Str("contentType", contentType).Msg("Picture fetch returned non-image content type")
		return nil, fmt.Errorf("unexpected content type: %s", contentType)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Error().Str("url", targetURL).Msgf("Failed to read fetch response: %s", err.Error())
		return nil, err
	}
	return data, nil
}
