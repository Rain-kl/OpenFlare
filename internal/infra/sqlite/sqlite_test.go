// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSQLiteLegacyTimeAndDSN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	database, err := gorm.Open(Open(path+"?_pragma=busy_timeout%285000%29"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := database.DB()
	require.NoError(t, err)
	defer conn.Close()
	var timeout int
	require.NoError(t, conn.QueryRow("PRAGMA busy_timeout").Scan(&timeout))
	require.Equal(t, 5000, timeout)

	_, err = conn.Exec("CREATE TABLE events (t datetime NOT NULL)")
	require.NoError(t, err)
	const legacy = "2026-12-10 23:59:59.999123+08:00"
	_, err = conn.Exec("INSERT INTO events VALUES(?)", legacy)
	require.NoError(t, err)
	var stamp time.Time
	require.NoError(t, conn.QueryRow("SELECT t FROM events").Scan(&stamp))
	require.Equal(t, "2026-12-10T15:59:59.999123Z", stamp.UTC().Format(time.RFC3339Nano))
	_, err = conn.Exec("INSERT INTO events VALUES(?)", stamp)
	require.NoError(t, err)
	var recorded string
	require.NoError(t, conn.QueryRow("SELECT CAST(t AS TEXT) FROM events WHERE rowid=2").Scan(&recorded))
	require.Equal(t, legacy, recorded)
}
