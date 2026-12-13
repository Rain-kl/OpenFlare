// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"math"
	"net/netip"
	"testing"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/require"
)

type profileReaderFunc func(context.Context, []netip.Addr, time.Time) (map[netip.Addr]IPAssessment, error)

func (f profileReaderFunc) Assessments(ctx context.Context, ips []netip.Addr, at time.Time) (map[netip.Addr]IPAssessment, error) {
	return f(ctx, ips, at)
}

func TestIPAssessmentContract(t *testing.T) {
	now := time.Now().UTC()
	rows := []m.NodeAccessLogIPSummary{{RemoteAddr: "192.0.2.10", TotalRequests: 11}, {RemoteAddr: "2001:db8::1"}, {RemoteAddr: "-"}}
	none := attachAssessments(t.Context(), rows, now, nil)
	require.Equal(t, IPAssessment{Status: "pending"}, none[0].Assessment)
	require.Equal(t, IPAssessment{Status: "insufficient"}, none[2].Assessment)
	zero, confidence := 0, 0.8
	fake := IPAssessment{Status: "scored", Score: &zero, Confidence: &confidence, AssessedAt: &now, ModelVersion: "test-only"}
	calls := 0
	reader := profileReaderFunc(func(ctx context.Context, ips []netip.Addr, at time.Time) (map[netip.Addr]IPAssessment, error) {
		calls++
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		require.Equal(t, now, at)
		require.Equal(t, []netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::1")}, ips)
		return map[netip.Addr]IPAssessment{ips[0]: fake, netip.MustParseAddr("192.0.2.11"): fake}, nil
	})
	got := attachAssessments(t.Context(), rows, now, reader)
	require.Equal(t, 1, calls)
	require.Len(t, got, 3)
	require.Equal(t, fake, got[0].Assessment)
	require.Nil(t, got[1].Assessment.Score)
	require.Nil(t, got[2].Assessment.Confidence)
	failed := attachAssessments(t.Context(), rows, now, profileReaderFunc(func(context.Context, []netip.Addr, time.Time) (map[netip.Addr]IPAssessment, error) {
		return nil, errors.New("unavailable")
	}))
	require.Equal(t, IPAssessment{Status: "unavailable"}, failed[0].Assessment)
	require.Equal(t, rows[0], failed[0].Summary)
	for _, score := range []int{-1, 101} {
		fake.Score = &score
		require.Equal(t, IPAssessment{Status: "unavailable"}, validateAssessment(fake, now))
	}
	fake.Score = &zero
	require.Equal(t, IPAssessment{Status: "unavailable"}, validateAssessment(fake, now.Add(-time.Second)))
	confidence = math.NaN()
	require.Equal(t, IPAssessment{Status: "unavailable"}, validateAssessment(fake, now))
	fake.Status = "pending"
	require.Equal(t, IPAssessment{Status: "pending"}, validateAssessment(fake, now))
}

func TestReviewOnlyEvidenceCannotEnterGroup(t *testing.T) {
	now := time.Now().UTC()
	a := IPAssessment{Status: riskScored, Score: new(87), Confidence: new(1.0), AssessedAt: &now, ModelVersion: "test", ScanHits: 1}
	require.False(t, a.Above(70, now))
	a.UnattributedHits = new(1)
	require.False(t, a.Above(70, now))
	a.UnattributedHits = new(int)
	require.True(t, a.Above(70, now))
	a.WindowTruncated = true
	require.False(t, a.Above(70, now))
	a.WindowTruncated = false
	a.LegacyHits = 1
	require.False(t, a.Above(70, now))
	a.Status = riskInsufficient
	a.HTTPUnknown = 2
	require.Equal(t, IPAssessment{Status: riskInsufficient, HTTPUnknown: 2}, validateAssessment(a, now))
}
