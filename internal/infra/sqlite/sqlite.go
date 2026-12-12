// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package sqlite selects the single pure-Go SQLite registration for GORM.
package sqlite

import (
	"strings"

	"github.com/libtnb/sqlite"
	"gorm.io/gorm"
)

// Open preserves the existing SQLite timestamp encoding, including offsets.
// Avoid treating text expressions (such as CAST ... AS TEXT) as timestamps.
func Open(dsn string) gorm.Dialector {
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	dsn += separator + "_time_format=sqlite&_texttotime=0&_inttotime=0"
	return sqlite.Open(dsn)
}
