// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package githubrelease

import (
	"context"
	"crypto/tls"
	"errors"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/integration/artifactfetch"
	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

const (
	clientTimeout         = 10 * time.Minute
	dialTimeout           = 30 * time.Second
	dialKeepAlive         = 30 * time.Second
	responseHeaderTimeout = 30 * time.Second
	maxRedirects          = 5
	maxRetryAfterSeconds  = math.MaxInt64 / int64(time.Second)
)

var (
	errRedirectLimit = errors.New("GitHub Release asset redirect limit exceeded")
)

type clientOptions struct {
	baseURL       string
	resolver      artifactfetch.Resolver
	dialContext   func(context.Context, string, string) (net.Conn, error)
	tlsConfig     *tls.Config
	allowHTTP     bool
	createTemp    func(string, string) (*os.File, error)
	now           func() time.Time
	clientTimeout time.Duration
}

func defaultClientOptions() clientOptions {
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: dialKeepAlive}
	return clientOptions{
		baseURL:       defaultAPIBaseURL,
		resolver:      net.DefaultResolver,
		dialContext:   dialer.DialContext,
		tlsConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		createTemp:    os.CreateTemp,
		now:           time.Now,
		clientTimeout: clientTimeout,
	}
}

func newClient(options clientOptions) *Client {
	if options.baseURL == "" {
		options.baseURL = defaultAPIBaseURL
	}
	if options.resolver == nil {
		options.resolver = net.DefaultResolver
	}
	if options.dialContext == nil {
		dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: dialKeepAlive}
		options.dialContext = dialer.DialContext
	}
	if options.tlsConfig == nil {
		options.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if options.createTemp == nil {
		options.createTemp = os.CreateTemp
	}
	if options.now == nil {
		options.now = time.Now
	}
	if options.clientTimeout <= 0 {
		options.clientTimeout = clientTimeout
	}

	secureDial := artifactfetch.PublicDialer(options.resolver, options.dialContext)
	transport := httppool.NewTransport(httppool.TransportOptions{
		Proxy:                 nil,
		DialContext:           secureDial,
		TLSClientConfig:       options.tlsConfig,
		ResponseHeaderTimeout: responseHeaderTimeout,
		TraceFilter: func(request *http.Request) bool {
			return request.URL == nil || request.URL.RawQuery == ""
		},
	})
	httpClient := &http.Client{Timeout: options.clientTimeout, Transport: transport}
	httpClient.CheckRedirect = func(next *http.Request, previous []*http.Request) error {
		if len(previous) > maxRedirects {
			return errRedirectLimit
		}
		if err := artifactfetch.ValidateTarget(next.Context(), next.URL, options.resolver, options.allowHTTP); err != nil {
			return err
		}
		if len(previous) > 0 && !sameHost(previous[len(previous)-1].URL, next.URL) {
			stripCrossHostHeaders(next)
		}
		return nil
	}
	return &Client{
		httpClient: httpClient,
		baseURL:    strings.TrimRight(options.baseURL, "/"),
		createTemp: options.createTemp,
		now:        options.now,
	}
}

func applyMetadataHeaders(request *http.Request, etag string) {
	request.Header.Set("Accept", metadataAccept)
	request.Header.Set("User-Agent", defaultUserAgent)
	request.Header.Set("X-Github-Api-Version", APIVersion)
	if etag = safeETag(etag); etag != "" {
		request.Header.Set("If-None-Match", etag)
	}
}

func applyAssetHeaders(request *http.Request) {
	request.Header.Set("Accept", assetAccept)
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", defaultUserAgent)
	request.Header.Set("X-Github-Api-Version", APIVersion)
}

func stripCrossHostHeaders(request *http.Request) {
	for _, header := range []string{
		"Authorization",
		"Cookie",
		"Proxy-Authorization",
		"Referer",
		"If-None-Match",
		"If-Modified-Since",
		"X-GitHub-Api-Version",
	} {
		request.Header.Del(header)
	}
}

func sameHost(left *url.URL, right *url.URL) bool {
	if left == nil || right == nil {
		return false
	}
	return strings.EqualFold(left.Hostname(), right.Hostname()) && effectivePort(left) == effectivePort(right)
}

func effectivePort(target *url.URL) string {
	if port := target.Port(); port != "" {
		return port
	}
	if strings.EqualFold(target.Scheme, "https") {
		return "443"
	}
	return "80"
}

func responseRetryAt(response *http.Response, now time.Time) *time.Time {
	if response == nil {
		return nil
	}
	if retryAfter := strings.TrimSpace(response.Header.Get("Retry-After")); retryAfter != "" {
		if seconds, err := strconv.ParseInt(retryAfter, 10, 64); err == nil && seconds >= 0 && seconds <= maxRetryAfterSeconds {
			retryAt := now.Add(time.Duration(seconds) * time.Second)
			return &retryAt
		}
		if retryAt, err := http.ParseTime(retryAfter); err == nil {
			retryAt = retryAt.UTC()
			return &retryAt
		}
	}
	if strings.TrimSpace(response.Header.Get("X-Ratelimit-Remaining")) != "0" {
		return nil
	}
	reset, err := strconv.ParseInt(strings.TrimSpace(response.Header.Get("X-Ratelimit-Reset")), 10, 64)
	if err != nil || reset <= 0 {
		return nil
	}
	retryAt := time.Unix(reset, 0).UTC()
	return &retryAt
}
