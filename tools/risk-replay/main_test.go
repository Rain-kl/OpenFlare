// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/riskreplay"
	"github.com/stretchr/testify/require"
)

func TestReplayRequiresUnchangedPrefixAndPreservesPriorSnapshot(t *testing.T) {
	var in input
	const example = `{"plan":{"deployment":"lab","window_us":100,"gap_us":30,"as_of_us":1000},"facts":[{"deployment":"lab","kind":"ordinary","request_id":"11111111111111111111111111111111","started_at_us":965,"available_at_us":985,"site_route_id":1,"canonical_host":"example.org","remote_addr":"192.0.2.12","client_ip_source":"peer"}]}`
	require.NoError(t, json.Unmarshal([]byte(example), &in))
	read := func() (output, error) {
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		return run(bytes.NewReader(raw))
	}
	first, err := read()
	require.NoError(t, err)
	dir, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer dir.Close()
	require.NoError(t, save(dir, "first.json", first))
	require.ErrorIs(t, save(dir, "first.json", first), os.ErrExist)
	in.Previous = &first.Cursor
	in.Facts = append(in.Facts, in.Facts[0])
	in.Study = &riskreplay.Study{Deployment: "lab", AsOf: 1000, Horizon: 60, ReviewBudget: 1}
	second, err := read()
	require.NoError(t, err)
	require.Equal(t, first.Report.Ranking, second.Report.Ranking)
	require.Equal(t, 2, second.Cursor.Rows)
	require.Equal(t, 1, second.Reviewed.UnknownSelected)
	in.Facts[0].Site = 4
	_, err = read()
	require.Error(t, err)
	_, err = run(strings.NewReader(strings.Replace(example, "ordinary", "ordinary\",\"headers\":\"not accepted", 1)))
	require.Error(t, err)
}
