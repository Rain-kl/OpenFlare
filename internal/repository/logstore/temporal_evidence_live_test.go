//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestTemporalEvidenceLiveCH(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	st, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	checkEvidence(t, st.AccessLogs)
}
