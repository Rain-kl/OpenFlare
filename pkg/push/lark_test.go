// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLarkPusher_SendAndValidate(t *testing.T) {
	pusher := &LarkPusher{}
	require.Error(t, pusher.ValidateConfig(Config{}))
	require.Error(t, pusher.ValidateConfig(Config{URL: "ftp://example.com"}))
	require.NoError(t, pusher.ValidateConfig(Config{URL: "https://open.feishu.cn/hook"}))

	t.Run("default interactive card with signature", func(t *testing.T) {
		var got larkMessageRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
		}))
		defer srv.Close()

		_, err := pusher.Send(context.Background(), Config{
			Channel: "lark",
			URL:     srv.URL,
			Secret:  "lark-secret",
		}, "", map[string]any{
			"title":   "Node Offline",
			"content": "edge-1 missed heartbeat",
			"level":   "CRITICAL",
		}, "", nil)
		require.NoError(t, err)
		require.Equal(t, msgTypeInteractive, got.MessageType)
		require.NotNil(t, got.Card)
		require.Equal(t, "red", got.Card.Header.Template)
		require.Equal(t, "Node Offline", got.Card.Header.Title.Content)
		require.NotEmpty(t, got.Timestamp)
		require.NotEmpty(t, got.Sign)
	})

	t.Run("structured JSON template maps to card", func(t *testing.T) {
		var got larkMessageRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			_, _ = w.Write([]byte(`{"code":0}`))
		}))
		defer srv.Close()

		_, err := pusher.Send(context.Background(), Config{URL: srv.URL}, "", map[string]any{
			"node": "edge-2",
		}, `{"title":"Alert","content":"{{node}} down","level":"IMPORTANT"}`, nil)
		require.NoError(t, err)
		require.NotNil(t, got.Card)
		require.Equal(t, "orange", got.Card.Header.Template)
		require.Equal(t, "edge-2 down", got.Card.Elements[0].Text.Content)
	})

	t.Run("non-zero response code fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":9499,"msg":"invalid sign"}`))
		}))
		defer srv.Close()

		_, err := pusher.Send(context.Background(), Config{URL: srv.URL}, "", map[string]any{"content": "hi"}, "", nil)
		require.ErrorContains(t, err, "9499")
	})
}
