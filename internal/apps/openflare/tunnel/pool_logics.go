// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

func resolvePoolIDForMutation(ctx context.Context, requestedPoolID uint, poolKey string) (uint, error) {
	if requestedPoolID > 0 {
		pool, err := repository.GetTunnelRelayPoolByID(ctx, requestedPoolID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, newNotFoundError(errPoolNotFound)
			}
			return 0, err
		}
		return pool.ID, nil
	}
	if trimmedKey := strings.ToLower(strings.TrimSpace(poolKey)); trimmedKey != "" {
		pool, err := repository.GetTunnelRelayPoolByKey(ctx, trimmedKey)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, newNotFoundError(errPoolNotFound)
			}
			return 0, err
		}
		return pool.ID, nil
	}
	pool, err := repository.GetDefaultTunnelRelayPool(ctx)
	if err == nil {
		return pool.ID, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return 0, err
}

func encodeJSONObject(values map[string]any) (string, error) {
	if len(values) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeJSONObject(ctx context.Context, raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return map[string]any{}
	}
	out := make(map[string]any)
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		logger.WarnF(ctx, "decode json object failed: %v", err)
		return map[string]any{}
	}
	return out
}

func encodeJSONStringSlice(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func decodeJSONStringSlice(ctx context.Context, raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		logger.WarnF(ctx, "decode json string slice failed: %v", err)
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}
