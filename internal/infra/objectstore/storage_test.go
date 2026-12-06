// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package objectstore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestS3RangeRequiresExactResponse(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bucket/backup" && r.Header.Get("Authorization") != "" {
			_, _ = io.WriteString(w, "backup")
			return
		}
		if r.Header.Get("Range") != "bytes=1-3" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/bucket/valid" {
			if r.URL.Query().Has("X-Amz-Signature") &&
				(r.Header.Get("X-Agent-Token") != "" || r.URL.Query().Get("X-Amz-Expires") != "60") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", "bytes 1-3/5")
			w.Header().Set("Content-Length", "3")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "bcd")
			return
		}
		_, _ = io.WriteString(w, "abcde")
	}))
	t.Cleanup(endpoint.Close)
	ctx := context.Background()
	backend, err := newS3Backend(ctx, ObjectConfig{
		Endpoint: endpoint.URL, Region: "us-east-1", Bucket: "bucket",
		AccessKeyID: "test", SecretAccessKey: "test", PathStyle: true, CDNURL: "http://127.0.0.1:0",
	})
	require.NoError(t, err)
	span := ByteRange{Offset: 1, Length: 3, Size: 5}
	obj, err := GetRange(ctx, backend, "valid", span)
	require.NoError(t, err)
	data, err := io.ReadAll(obj.Body)
	require.NoError(t, err)
	require.NoError(t, obj.Body.Close())
	require.Equal(t, "bcd", string(data))
	signed, err := PresignRead(ctx, backend, "valid", time.Minute)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
	require.NoError(t, err)
	require.NotEmpty(t, request.URL.Query().Get("X-Amz-Signature"))
	request.Header.Set("Range", span.requestHeader())
	response, err := endpoint.Client().Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusPartialContent, response.StatusCode)
	_, err = GetRange(ctx, backend, "ignores-range", span)
	require.Error(t, err)
	obj, err = GetFromOrigin(ctx, backend, "backup")
	require.NoError(t, err)
	data, err = io.ReadAll(obj.Body)
	require.NoError(t, err)
	require.NoError(t, obj.Body.Close())
	require.Equal(t, "backup", string(data))
}

func TestStorageCache(t *testing.T) {
	// 1. Reset cache
	ResetCache()

	if activeConfigJSON != "" || activeDriver != "" || activeBackend != nil || !lastChecked.IsZero() {
		t.Fatal("ResetCache did not clear cache variables")
	}

	// 2. Set up cache manually
	expectedConfig := Config{
		Driver: DriverLocal,
		Local:  LocalConfig{Root: t.TempDir()},
	}
	cfgJSON, err := json.Marshal(expectedConfig)
	if err != nil {
		t.Fatalf("Marshal config failed: %v", err)
	}

	cacheMutex.Lock()
	activeConfigJSON = string(cfgJSON)
	lastChecked = time.Now()
	cacheMutex.Unlock()

	// 3. Call LoadConfig and verify it loads from cache (doesn't hit database, which would fail/panic because DB is not initialized)
	ctx := context.Background()
	loadedCfg, err := LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if loadedCfg.Driver != expectedConfig.Driver || loadedCfg.Local.Root != expectedConfig.Local.Root {
		t.Errorf("Loaded config %+v, expected %+v", loadedCfg, expectedConfig)
	}

	// 4. Test Active() returns cached driver and backend
	mockBnd := &functionBackend{
		put:    func(context.Context, string, io.Reader, int64, string) error { return nil },
		get:    func(context.Context, string) (*Object, error) { return nil, nil },
		delete: func(context.Context, string) error { return nil },
	}

	cacheMutex.Lock()
	activeBackend = mockBnd
	activeDriver = DriverLocal
	cacheMutex.Unlock()

	drv, bnd, err := Active(ctx)
	if err != nil {
		t.Fatalf("Active failed: %v", err)
	}
	if drv != DriverLocal || bnd != mockBnd {
		t.Errorf("Active returned driver %v, backend %v; expected %v, %v", drv, bnd, DriverLocal, mockBnd)
	}

	// 5. Test ResetCache again
	ResetCache()
	if activeConfigJSON != "" || activeDriver != "" || activeBackend != nil || !lastChecked.IsZero() {
		t.Fatal("ResetCache did not clear cache variables after setting them")
	}
}

func TestStorageCachePubSub(t *testing.T) {
	// 1. Start miniredis
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("Failed to run miniredis: %v", err)
	}
	defer mr.Close()

	// 2. Initialize Redis client
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer rdb.Close()

	// 3. Set db.Redis to our client
	oldRedis := db.Redis
	db.Redis = rdb
	defer func() {
		db.Redis = oldRedis
	}()

	// Reset cache and set some cached config
	ResetCache()
	cacheMutex.Lock()
	activeConfigJSON = "some_config"
	lastChecked = time.Now()
	cacheMutex.Unlock()

	// 4. Force trigger lazy initialization of subscription
	// Reset the listener so it runs with the test miniredis client
	StopPubSubListener()
	defer StopPubSubListener()
	ctx := context.Background()

	// Create mock backend for Active call
	mockBnd := &functionBackend{
		put:    func(context.Context, string, io.Reader, int64, string) error { return nil },
		get:    func(context.Context, string) (*Object, error) { return nil, nil },
		delete: func(context.Context, string) error { return nil },
	}
	cacheMutex.Lock()
	activeBackend = mockBnd
	activeDriver = DriverLocal
	cacheMutex.Unlock()

	_, _, _ = Active(ctx) // This calls startPubSubListener()

	// Wait until subscriber is registered in miniredis, then publish invalidation.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		PublishCacheInvalidation(ctx)
		cacheMutex.RLock()
		cleared := activeConfigJSON == ""
		cacheMutex.RUnlock()
		if cleared {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("Memory cache was not cleared after Redis Pub/Sub broadcast")
}
