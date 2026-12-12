// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"fmt"
	"math"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The benign fixture's labels are explicit test inputs, not inferred by the
// tool. Two tied sources differ only by the presence of a temporal annotation.
func reviewRound(t *testing.T, step int) Round {
	t.Helper()
	p := experiment()
	p.AsOf += int64(step) * 2 * p.Window
	r := Round{Plan: p, Complete: true}
	for i := range 6 {
		f := example(step*10+i+1, time.Duration(i)*time.Hour)
		f.IP = netip.MustParseAddr(fmt.Sprintf("192.0.2.%d", i+1))
		f.Started += int64(step) * 2 * p.Window
		f.Available = f.Started
		if i >= 4 {
			f.Kind = "ordinary"
		}
		r.Facts = append(r.Facts, f)
		if i == 1 || i == 3 {
			f.Kind = repeatedRule
			f.EvidenceID = fmt.Sprintf("%064x", step*10+i+1)
			r.Facts = append(r.Facts, f)
		}
	}
	summary, err := Build(p, r.Facts)
	require.NoError(t, err)
	s, err := summary.BlindSheet(Study{Deployment: p.Deployment, AsOf: p.AsOf, Horizon: time.Hour.Microseconds(), ReviewBudget: 2})
	require.NoError(t, err)
	s.ReviewedAt = p.AsOf + s.Horizon
	for i := range s.Labels {
		l := &s.Labels[i]
		l.Visible, l.Independent = true, true
		l.Outcome = "verified_normal"
		if i == 1 || i == 3 {
			l.Outcome = "new_episode"
			l.NewEpisodeStart = p.AsOf + 1
		}
	}
	s.Labels[5].Visible = false
	r.Study = s
	return r
}

func labTrial(t *testing.T) Trial {
	t.Helper()
	return Trial{Training: []Round{reviewRound(t, 0)}, Validation: []Round{reviewRound(t, 1)}, HalfLife: time.Hour.Microseconds(), L2: 0.1, MinClass: 2}
}

func TestFrozenTrialFitsTrainingOnlyAndSpendsEqualBudget(t *testing.T) {
	input := labTrial(t)
	f, err := input.Freeze()
	require.NoError(t, err)
	second, err := input.Freeze()
	require.NoError(t, err)
	require.Equal(t, f, second)
	require.Len(t, f.Digest, 64)
	require.Equal(t, []int{2, 3, 1}, []int{f.TrainingPositives, f.TrainingNegatives, f.TrainingUnknown})
	require.Equal(t, 1, f.Validation.Count.TP)
	require.Equal(t, 2, f.Validation.Type.TP)
	require.NotEqual(t, f.TypeBeta, f.RecencyBeta)
	for _, m := range []*Metrics{&f.Validation.Count, f.Validation.Type, f.Validation.Recency} {
		require.Equal(t, 2, m.TP+m.FP+m.UnknownSelected)
		require.Equal(t, 6, m.TP+m.FP+m.FN+m.TN+m.UnknownSelected+m.UnknownOther)
	}
	require.Nil(t, f.Validation.Count.Brier)
	require.InDelta(t, 1.0, *f.Validation.Type.Precision, 1e-9)
	require.Less(t, *f.Validation.Type.Brier, 0.25)

	// Censor a validation case. It still consumes its original slot and
	// may affect metrics and the lock, but never the fit or selection.
	input.Validation[0].Study.Labels[1].Independent = false
	changed, err := input.Freeze()
	require.NoError(t, err)
	require.Equal(t, f.TypeBeta, changed.TypeBeta)
	require.Equal(t, f.RecencyBeta, changed.RecencyBeta)
	require.NotEqual(t, f.Digest, changed.Digest)
	require.Equal(t, 1, changed.Validation.Type.TP)
	require.Equal(t, 1, changed.Validation.Type.UnknownSelected)
}

func TestTrialRequiresReliableInputsAndMatureSeparatedSplits(t *testing.T) {
	for _, change := range []func(*Trial){
		func(s *Trial) { s.Training = nil },
		func(s *Trial) { s.Validation = nil },
		func(s *Trial) { s.MinClass = 0 },
		func(s *Trial) { s.HalfLife = 0 },
		func(s *Trial) { s.L2 = math.NaN() },
		func(s *Trial) { s.L2 = 0 },
		func(s *Trial) { s.Validation = s.Training },
		func(s *Trial) { s.Validation[0].Plan.Gap++ },
		func(s *Trial) { s.Validation[0].Study.ReviewBudget++ },
		func(s *Trial) { s.Training[0].Study.Snapshot = "" },
		func(s *Trial) { s.Validation[0].Complete = false },
		func(s *Trial) { s.Training[0].Study.ReviewedAt = s.Validation[0].Plan.AsOf },
		func(s *Trial) { s.Validation[0].Facts[0].Available = 0 },
	} {
		s := labTrial(t)
		change(&s)
		_, err := s.Freeze()
		require.Error(t, err)
	}
	s := labTrial(t)
	s.Training[0].Study.ReviewedAt--
	f, err := s.Freeze()
	require.NoError(t, err)
	require.Equal(t, "insufficient_training_labels", f.Reason)
	require.Nil(t, f.TypeBeta)
	require.Nil(t, f.Validation.Type)
	require.Nil(t, f.Validation.Recency)
	require.Equal(t, 1, f.Validation.Count.TP)

	s = labTrial(t)
	s.Validation[0].Facts[0].RequestID = s.Training[0].Facts[0].RequestID
	_, err = s.Freeze()
	require.ErrorContains(t, err, "reused")
}

func TestTypeAndDecayRespectAvailabilityAndRuleCorrelation(t *testing.T) {
	p := experiment()
	f := example(1, time.Hour)
	n := example(2, time.Hour+time.Second)
	hit := n
	hit.Kind, hit.EvidenceID, hit.Available = repeatedRule, fmt.Sprintf("%064x", 1), p.AsOf
	early := p
	early.AsOf--
	for _, plan := range []Plan{early, p} {
		r, err := Build(plan, []Fact{f, n, hit, hit})
		require.NoError(t, err)
		rows := samples(r, nil, time.Hour.Microseconds())
		require.Len(t, rows, 1)
		if plan == early {
			require.Equal(t, features{1, math.Log1p(1), 0, math.Log1p(2)}, rows[0].raw)
		} else {
			require.Equal(t, features{1, 0, math.Log1p(1), math.Log1p(2)}, rows[0].raw)
			require.Equal(t, features{1, 0, math.Log1p(0.5), math.Log1p(2)}, rows[0].aged)
		}
	}
}

func TestLogisticGradientMatchesFiniteDifferences(t *testing.T) {
	r := reviewRound(t, 0)
	report, err := Build(r.Plan, r.Facts)
	require.NoError(t, err)
	labels, err := report.reviewed(r.Study)
	require.NoError(t, err)
	rows := samples(report, labels, time.Hour.Microseconds())
	b := []float64{0.3, -0.7, 0.2, 0.8}
	const eps = 1e-6
	for _, aged := range []bool{false, true} {
		grad := make([]float64, len(b))
		loss(rows, aged, 0.2, b, grad)
		for i := range b {
			hi, lo := slices.Clone(b), slices.Clone(b)
			hi[i] += eps
			lo[i] -= eps
			fd := (loss(rows, aged, 0.2, hi, nil) - loss(rows, aged, 0.2, lo, nil)) / (2 * eps)
			require.InDelta(t, fd, grad[i], 1e-8)
		}
	}
}

// Change only the population, then bind a new independent sheet. Test labels
// remain synthetic and the site cohort has no common routes, hosts or IPs.
func isolatedRound(t *testing.T) Round {
	t.Helper()
	r := reviewRound(t, 3)
	for i, f := range r.Facts {
		r.Facts[i].Site = 99
		r.Facts[i].CanonicalHost = "reserved.example"
		r.Facts[i].IP = netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", f.IP.As4()[3]))
	}
	for i, l := range r.Study.Labels {
		r.Study.Labels[i].IP = netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", l.IP.As4()[3]))
	}
	b, err := Build(r.Plan, r.Facts)
	require.NoError(t, err)
	r.Study.Snapshot, err = b.binding(r.Study)
	require.NoError(t, err)
	return r
}

func TestFinalHoldoutRequiresFrozenTrialAndSeparatesSites(t *testing.T) {
	trial := labTrial(t)
	f, err := trial.Freeze()
	require.NoError(t, err)
	exam := Holdout{Trial: trial, Frozen: f.Digest, Later: []Round{reviewRound(t, 2)}}
	result, err := exam.Compare()
	require.NoError(t, err)
	require.Nil(t, result.Sites)
	require.Equal(t, f.Digest, result.Frozen)
	require.Equal(t, 1, result.Later.Count.TP)
	require.Equal(t, 2, result.Later.Type.TP)
	require.Equal(t, 1, result.Later.Count.UnknownOther)
	require.Equal(t, 2, result.Later.Count.UnknownPositive.FN)
	require.Equal(t, 3, result.Later.Count.UnknownNegative.TN)

	exam.Sites = []Round{isolatedRound(t)}
	exam.Sites[0].Study.Labels[1].Outcome = "disputed"
	exam.Sites[0].Study.Labels[1].NewEpisodeStart = 0
	next, err := exam.Compare()
	require.NoError(t, err)
	require.Equal(t, result.Later, next.Later)
	require.Equal(t, 1, next.Sites.Type.UnknownSelected)
	require.Equal(t, 1, next.Sites.Type.TP)
	require.Equal(t, 2, next.Sites.Type.UnknownPositive.TP)
	require.Equal(t, 1, next.Sites.Type.UnknownNegative.FP)
	require.Equal(t, 0.5, *next.Sites.Type.UnknownNegative.Precision)
	require.Equal(t, 1.0, *next.Sites.Type.UnknownPositive.Precision)

	for _, edit := range []func(*Round){
		func(r *Round) { r.Facts[0].Site = 2 },
		func(r *Round) { r.Facts[0].CanonicalHost = "dEMO.example." },
		func(r *Round) { r.Facts[len(r.Facts)-1].IP = netip.MustParseAddr("::ffff:192.0.2.5") },
	} {
		exam.Sites[0] = isolatedRound(t)
		edit(&exam.Sites[0])
		_, err = exam.Compare()
		require.ErrorContains(t, err, "overlap")
	}
}

func TestHoldoutRejectsLateTuningInvalidTimeAndSharedIdentifiers(t *testing.T) {
	for _, change := range []func(*Holdout){
		func(h *Holdout) { h.Frozen = "" },
		func(h *Holdout) { h.Frozen = "other" },
		func(h *Holdout) { h.Trial.HalfLife++ },
		func(h *Holdout) { h.Trial.Validation[0].Study.Labels[0].Visible = false },
		func(h *Holdout) { h.Trial.Training[0].Study.Labels[1].Independent = false },
		func(h *Holdout) { h.Later = nil },
		func(h *Holdout) { h.Later = h.Trial.Validation },
		func(h *Holdout) { h.Later[0].Study.ReviewBudget++ },
		func(h *Holdout) { h.Later[0].Facts[0].RequestID = h.Trial.Training[0].Facts[0].RequestID },
		func(h *Holdout) { h.Later[0].Facts[2].EvidenceID = h.Later[0].Facts[5].EvidenceID },
	} {
		trial := labTrial(t)
		f, err := trial.Freeze()
		require.NoError(t, err)
		h := Holdout{Trial: trial, Frozen: f.Digest, Later: []Round{reviewRound(t, 2)}}
		change(&h)
		_, err = h.Compare()
		require.Error(t, err)
	}
}
