// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"io"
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

func TestBlindSheetIncludesAllSourcesWithoutDetectionOrderOrFeatures(t *testing.T) {
	const sample = `{
		"plan":{"deployment":"lab","window_us":100,"gap_us":30,"as_of_us":1000},
		"study":{"deployment":"lab","as_of_us":1000,"horizon_us":100,"review_budget":1},
		"facts":[
		{"deployment":"lab","kind":"effective_attack_rule","version":"test-v1","request_id":"11111111111111111111111111111111","started_at_us":965,"available_at_us":985,"site_route_id":1,"canonical_host":"example.org","remote_addr":"192.0.2.11","client_ip_source":"peer"},
		{"deployment":"lab","kind":"ordinary","request_id":"22222222222222222222222222222222","started_at_us":930,"available_at_us":930,"site_route_id":1,"canonical_host":"example.org","remote_addr":"::ffff:192.0.2.10","client_ip_source":"peer"}
		]}`
	s, err := blind(strings.NewReader(sample))
	require.NoError(t, err)
	require.Len(t, s.Snapshot, 64)
	require.Len(t, s.Labels, 2)
	require.Equal(t, "192.0.2.10", s.Labels[0].IP.String())
	require.Equal(t, "192.0.2.11", s.Labels[1].IP.String())
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	for _, concealed := range []string{"ranking", "request_id", "episode_start", "test-v1", "example.org", "effective_attack_rule"} {
		require.NotContains(t, string(raw), concealed)
	}

	var in input
	require.NoError(t, json.Unmarshal([]byte(sample), &in))
	in.Study = &s
	s.ReviewedAt = 1100
	for i := range s.Labels {
		s.Labels[i].Independent, s.Labels[i].Visible = true, true
	}
	s.Labels[0].Outcome = "disputed"
	s.Labels[1].Outcome, s.Labels[1].NewEpisodeStart = "new_episode", 1100
	encoded := func() io.Reader {
		d, err := json.Marshal(in)
		require.NoError(t, err)
		return bytes.NewReader(d)
	}
	_, err = blind(encoded())
	require.Error(t, err)
	out, err := run(encoded())
	require.NoError(t, err)
	require.Equal(t, 1, out.Reviewed.TP)
	require.Equal(t, 1, out.Reviewed.UnknownOther)

	in.Facts[0].Available = 1001
	_, err = run(encoded())
	require.ErrorContains(t, err, "changed")
	in.Facts[0].Available = 985
	s.ReviewBudget++
	_, err = run(encoded())
	require.ErrorContains(t, err, "changed")
	s.ReviewBudget--
	s.Labels[1].Outcome = "verified_normal"
	_, err = run(encoded())
	require.ErrorContains(t, err, "start time")
	s.Labels[1].NewEpisodeStart = 0
	s.Labels[1].Outcome = "autodetected"
	_, err = run(encoded())
	require.ErrorContains(t, err, "unrecognized")
	s.Labels[1] = s.Labels[0]
	_, err = run(encoded())
	require.ErrorContains(t, err, "duplicate")
}
