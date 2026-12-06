// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	defaultContentType = "application/octet-stream"
	storageDirPerm     = 0o750
	storageFilePerm    = 0o600
	configCacheTTL     = 5 * time.Second
)

// Object describes a readable stored object.
type Object struct {
	CachePath     string
	Body          io.ReadCloser
	ContentLength int64
	ContentType   string
}

// PutResult describes the result of a successful Put operation.
type PutResult struct {
	Key    string
	Bucket string
}

// Backend defines storage operations used by the upload domain.
type Backend interface {
	Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) (PutResult, error)
	Get(ctx context.Context, key string) (*Object, error)
	Delete(ctx context.Context, key string) error
	Test(ctx context.Context) error
}

// GetFromOrigin reads an object without using the backend's configured CDN.
func GetFromOrigin(ctx context.Context, backend Backend, key string) (*Object, error) {
	switch backend := backend.(type) {
	case *s3Backend:
		return backend.getFromOrigin(ctx, key)
	case *ossBackend:
		return backend.getFromOrigin(ctx, key)
	default:
		return backend.Get(ctx, key)
	}
}

var (
	// IsEnabledFunc preserves the legacy S3 test hook while tests migrate to backend injection.
	IsEnabledFunc = func() bool { return false }
	mockBackend   Backend

	activeBackend    Backend
	activeDriver     Driver
	activeConfigJSON string
	lastChecked      time.Time
	cacheMutex       sync.RWMutex
)

// ConfigInvalidationChannel is the Redis pub/sub channel used to evict storage caches cluster-wide.
const ConfigInvalidationChannel = "storage:config_invalidation"

var storagePubSubListener = db.NewPubSubListener(
	[]string{ConfigInvalidationChannel},
	0,
	func(_ context.Context, _ *redis.Message) {
		ResetCache()
	},
)

// ResetCache clears the local cache for storage configuration and client singletons.
func ResetCache() {
	cacheMutex.Lock()
	defer cacheMutex.Unlock()
	activeBackend = nil
	activeDriver = ""
	activeConfigJSON = ""
	lastChecked = time.Time{}
}

// PublishCacheInvalidation broadcasts cache eviction to all nodes in the cluster via Redis.
func PublishCacheInvalidation(ctx context.Context) {
	_ = db.PublishInvalidation(ctx, ConfigInvalidationChannel, "reset")
}

// ensurePubSubListener starts the background subscriber for cache invalidations if Redis is available.
func ensurePubSubListener(ctx context.Context) {
	storagePubSubListener.Ensure(ctx)
}

// StopPubSubListener stops the Redis Pub/Sub subscription listener and allows re-initialization.
func StopPubSubListener() {
	storagePubSubListener.Stop()
}

func cachedConfigJSON() (string, bool) {
	cacheMutex.RLock()
	defer cacheMutex.RUnlock()
	if time.Since(lastChecked) < configCacheTTL && activeConfigJSON != "" {
		return activeConfigJSON, true
	}
	return "", false
}

// Active returns the configured active driver and backend, using an in-memory cache with 5s TTL.
func Active(ctx context.Context) (Driver, Backend, error) {
	if IsEnabledFunc() && mockBackend != nil {
		return DriverS3, mockBackend, nil
	}

	ensurePubSubListener(ctx)

	cacheMutex.RLock()
	if time.Since(lastChecked) < configCacheTTL && activeBackend != nil {
		d, b := activeDriver, activeBackend
		cacheMutex.RUnlock()
		return d, b, nil
	}
	cacheMutex.RUnlock()

	cacheMutex.Lock()
	defer cacheMutex.Unlock()

	// Double-check under write lock
	if time.Since(lastChecked) < configCacheTTL && activeBackend != nil {
		return activeDriver, activeBackend, nil
	}

	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyStorageConfig)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil, err
	}

	lastChecked = time.Now()

	// Reuse existing backend client singleton if configuration JSON matches
	if sc.Value == activeConfigJSON && activeBackend != nil {
		return activeDriver, activeBackend, nil
	}

	cfg, err := parseConfigJSON(sc.Value)
	if err != nil {
		return "", nil, fmt.Errorf("parse storage config: %w", err)
	}

	backend, err := NewBackend(ctx, cfg, cfg.Driver)
	if err != nil {
		return "", nil, err
	}

	activeDriver = cfg.Driver
	activeBackend = backend
	activeConfigJSON = sc.Value

	return activeDriver, activeBackend, nil
}

type functionBackend struct {
	put    func(context.Context, string, io.Reader, int64, string) error
	get    func(context.Context, string) (*Object, error)
	delete func(context.Context, string) error
}

func (b *functionBackend) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) (PutResult, error) {
	if err := b.put(ctx, key, body, size, contentType); err != nil {
		return PutResult{}, err
	}
	return PutResult{Key: key}, nil
}

func (b *functionBackend) Get(ctx context.Context, key string) (*Object, error) {
	return b.get(ctx, key)
}

func (b *functionBackend) Delete(ctx context.Context, key string) error {
	return b.delete(ctx, key)
}

func (b *functionBackend) Test(context.Context) error {
	return nil
}

// MockStorage replaces object operations for package tests and returns a restore function.
func MockStorage(
	put func(context.Context, string, io.Reader, int64, string) error,
	get func(context.Context, string) (*Object, error),
	deleteObject func(context.Context, string) error,
) func() {
	previous := mockBackend
	mockBackend = &functionBackend{put: put, get: get, delete: deleteObject}
	return func() {
		mockBackend = previous
	}
}

// NewBackend constructs a concrete backend from configuration.
func NewBackend(ctx context.Context, cfg Config, driver Driver) (Backend, error) {
	if driver == DriverS3 && mockBackend != nil {
		return mockBackend, nil
	}
	switch driver {
	case DriverLocal:
		return newLocalBackend(cfg.Local)
	case DriverS3:
		return newS3Backend(ctx, cfg.S3)
	case DriverR2:
		return newR2Backend(ctx, cfg.R2)
	case DriverMinIO:
		return newS3Backend(ctx, cfg.MinIO)
	case DriverOSS:
		return newOSSBackend(cfg.OSS)
	case DriverWebDAV:
		return newWebDAVBackend(cfg.WebDAV)
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", driver)
	}
}
