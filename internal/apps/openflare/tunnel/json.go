// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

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
