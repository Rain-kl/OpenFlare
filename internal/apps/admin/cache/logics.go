// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"context"
	"net/http"
	"strconv"

	"github.com/Rain-kl/OpenFlare/internal/infra/diskcache"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

var getDiskCache = diskcache.GetGlobalCache

// Status 磁盘缓存运行时状态响应结构体。
type Status = diskcache.Status

type updateCacheConfigRequest struct {
	MaxSizeMB  int64  `json:"max_size_mb" binding:"required,min=1"`
	TTLMinutes *int64 `json:"ttl_minutes" binding:"required,min=0"`
	LRUEnabled bool   `json:"lru_enabled"`
}

func getCacheStatus() diskcache.Status {
	return getDiskCache().Status()
}

func applyCacheConfig(ctx context.Context, req updateCacheConfigRequest) error {
	updates := []struct {
		key   string
		value string
	}{
		{model.ConfigKeyDiskCacheMaxSizeMB, strconv.FormatInt(req.MaxSizeMB, 10)},
		{model.ConfigKeyDiskCacheTTLMinutes, strconv.FormatInt(*req.TTLMinutes, 10)},
		{model.ConfigKeyDiskCacheLRUEnabled, strconv.FormatBool(req.LRUEnabled)},
	}
	for _, u := range updates {
		if err := settings.SaveOrUpdateSystemConfig(ctx, u.key, u.value); err != nil {
			return &apiError{
				status: http.StatusInternalServerError,
				msg:    errUpdateCacheConfigFailed,
				err:    err,
			}
		}
	}
	getDiskCache().ReloadConfig(ctx)
	return nil
}

func clearDiskCache() error {
	if err := getDiskCache().Clear(); err != nil {
		return &apiError{
			status: http.StatusInternalServerError,
			msg:    errClearCacheFailed,
			err:    err,
		}
	}
	return nil
}
