// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package settings

import (
	"context"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

// RequestDetailDays rejects signs, whitespace and ambiguous encodings.
func RequestDetailDays(value string) int {
	const maxDays = 30
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > maxDays || strconv.Itoa(n) != value {
		return 0
	}
	return n
}

// RequestDetailRetention rechecks both settings in one authoritative read.
// A missing row, invalid value or stale/unavailable database disables capture.
func RequestDetailRetention(ctx context.Context) time.Duration {
	keys := []string{model.ConfigKeyRequestDetailCaptureEnabled, model.ConfigKeyRequestDetailRetentionDays}
	values, err := PrimaryValues(ctx, keys)
	if err != nil || values[model.ConfigKeyRequestDetailCaptureEnabled] != "true" {
		return 0
	}
	const day = 24 * time.Hour
	return time.Duration(RequestDetailDays(values[model.ConfigKeyRequestDetailRetentionDays])) * day
}
