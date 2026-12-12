//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
)

func TestInvestigationHandoffLiveCH(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	testdb.OpenMigratedClickHouse(t)
	exerciseInvestigationHandoff(t, "clickhouse", conn)
}

func TestTemporalWorkerLiveCH(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	testdb.OpenMigratedClickHouse(t)
	exerciseTemporalWorker(t, "clickhouse")
}
