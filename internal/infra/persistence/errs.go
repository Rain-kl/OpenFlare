// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import "errors"

// ErrDatabaseNotInitialized indicates the primary relational DB handle is nil.
var ErrDatabaseNotInitialized = errors.New("database is not initialized")

const (
	errRedisHashSetFailed    = "failed to set redis hash: %w"
	errRedisHashDeleteFailed = "failed to delete redis hash field: %w"
	errUnmarshalDataFailed   = "failed to unmarshal data: %w"
	errMarshalDataFailed     = "failed to marshal data: %w"
	errRedisKeySetFailed     = "failed to set redis key: %w"
)
