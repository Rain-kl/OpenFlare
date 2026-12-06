// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/stretchr/testify/require"
)

func TestWriteRetriesReuseKeyAndRequestBody(t *testing.T) {
	var attempts atomic.Int32
	var key atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		received := r.Header.Get(automationcontract.IdempotencyKeyHeader)
		if attempt == 1 {
			key.Store(received)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"root_domain":"example.test"}` || !automationcontract.ValidIdempotencyKey(received) ||
			received != key.Load() || r.Header.Get(automationcontract.ContractHeader) != automationcontract.IdempotentRevision("contract") {
			t.Errorf("unexpected request %d: key=%q revision=%q body=%s err=%v", attempt, received, r.Header.Get(automationcontract.ContractHeader), body, err)
		}
		switch attempt {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
		case 2:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.Header().Set(automationcontract.InstanceHeader, "instance")
			_, _ = io.WriteString(w, `{"error_msg":"","data":{"zone_id":"42"}}`)
		}
	}))
	defer server.Close()

	profile := connectionProfile{Origin: server.URL, Prefix: "/api/v1", InstanceID: "instance"}
	result, err := profile.call(t.Context(), http.MethodPost, "/zones", "contract", "", []byte(`{"root_domain":"example.test"}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"zone_id":"42"}`, string(result))
	require.EqualValues(t, 3, attempts.Load())
}

func TestWriteUnknownOutcomeAndDefiniteFailure(t *testing.T) {
	for _, test := range []struct {
		name       string
		method     string
		status     int
		retryAfter string
		attempts   int
		unknown    bool
	}{
		{"write gateway error", http.MethodPost, http.StatusBadGateway, "", 3, true},
		{"long retry-after", http.MethodPost, http.StatusServiceUnavailable, "120", 1, true},
		{"definite rejection", http.MethodPost, http.StatusBadRequest, "", 1, false},
		{"read gateway error", http.MethodGet, http.StatusBadGateway, "", 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				if test.method != http.MethodGet && r.Header.Get(automationcontract.IdempotencyKeyHeader) != "explicit-key" {
					t.Error("explicit idempotency key was not sent")
				}
				w.Header().Set("X-OpenFlare-Error-Code", "TEST_ERROR")
				w.Header().Set("X-OpenFlare-Request-Id", "request-id")
				w.Header().Set("Retry-After", test.retryAfter)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, `{"error_msg":"test message","data":null}`)
			}))
			defer server.Close()

			profile := connectionProfile{Origin: server.URL, Prefix: "/api/v1"}
			_, err := profile.call(t.Context(), test.method, "/zones", "contract", "explicit-key", nil)
			require.ErrorContains(t, err, "TEST_ERROR: test message (request request-id)")
			var httpErr *operationHTTPError
			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, test.retryAfter, httpErr.retryAfter)
			if test.unknown {
				require.ErrorContains(t, err, "OUTCOME_UNKNOWN")
				require.ErrorContains(t, err, "--idempotency-key explicit-key")
			} else {
				require.NotContains(t, err.Error(), "OUTCOME_UNKNOWN")
			}
			require.EqualValues(t, test.attempts, attempts.Load())
		})
	}
}
