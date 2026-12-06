// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package artifactfetch

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

var (
	// ErrURL identifies a malformed or disallowed source.
	ErrURL = errors.New("invalid public HTTPS artifact URL")
	// ErrDownload identifies a failed source request or response.
	ErrDownload = errors.New("could not download artifact")
	// ErrSize identifies an artifact outside the caller's size limit.
	ErrSize = errors.New("artifact is empty or exceeds its size limit")
)

const maxRedirects = 5

var httpsClient = NewPublicClient(time.Minute, false)

// NewPublicClient checks every redirect and dials only validated public addresses.
func NewPublicClient(timeout time.Duration, allowHTTP bool) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: httppool.NewTransport(httppool.TransportOptions{
			DialContext:           PublicDialer(net.DefaultResolver, (&net.Dialer{Timeout: 10 * time.Second}).DialContext),
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			ResponseHeaderTimeout: 15 * time.Second,
			TraceFilter:           func(*http.Request) bool { return false },
		}),
		CheckRedirect: func(next *http.Request, previous []*http.Request) error {
			if len(previous) > maxRedirects {
				return ErrDownload
			}
			next.Header.Del("Referer")
			return ValidateTarget(next.Context(), next.URL, net.DefaultResolver, allowHTTP)
		},
	}
}

// DownloadHTTPS fetches an artifact from a public HTTPS source and returns its origin.
func DownloadHTTPS(ctx context.Context, rawURL string, limit int64) ([]byte, string, error) {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || ValidateTarget(ctx, target, net.DefaultResolver, false) != nil {
		return nil, "", ErrURL
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, "", ErrURL
	}
	request.Header.Set("Accept", "application/wasm,application/octet-stream,application/zip")
	request.Header.Set("Accept-Encoding", "identity")
	response, err := httpsClient.Do(request) //nolint:gosec // URL, redirects and actual dial addresses are checked
	if err != nil {
		return nil, "", ErrDownload
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, "", ErrDownload
	}
	if response.ContentLength > limit {
		return nil, "", ErrSize
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, "", ErrDownload
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, "", ErrSize
	}
	return data, target.Scheme + "://" + target.Host, nil
}
