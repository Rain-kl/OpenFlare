// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
)

// Round replays only source facts, never a supplied ranking or feature vector.
type Round struct {
	Plan     Plan   `json:"plan"`
	Facts    []Fact `json:"facts"`
	Study    Study  `json:"study"`
	Complete bool   `json:"lookback_complete"`
}

// Trial has no production defaults. Each candidate gets exactly the same
// calendar, audience and review budget as the count baseline.
type Trial struct {
	Training   []Round `json:"training"`
	Validation []Round `json:"validation"`
	HalfLife   int64   `json:"half_life_us"`
	L2         float64 `json:"l2"`
	MinClass   int     `json:"min_per_class"`
}

// Metrics count source-time pairs. Brier is an uncalibrated diagnostic only.
type Metrics struct {
	Evaluation
	Brier           *float64    `json:"brier,omitempty"`
	UnknownPositive *Evaluation `json:"all_unknown_positive,omitempty"`
	UnknownNegative *Evaluation `json:"all_unknown_negative,omitempty"`
}

// Comparison uses the same selected-slot denominator for all rankings.
type Comparison struct {
	Count   Metrics  `json:"a_count"`
	Type    *Metrics `json:"b_by_type,omitempty"`
	Recency *Metrics `json:"c_with_decay,omitempty"`
}

// Freeze records the validation result and a digest for a later blind test.
type Freeze struct {
	Version           string     `json:"version"`
	Digest            string     `json:"frozen_sha256"`
	TrainingPositives int        `json:"training_positives"`
	TrainingNegatives int        `json:"training_negatives"`
	TrainingUnknown   int        `json:"training_unknown"`
	TypeBeta          []float64  `json:"b_coefficients,omitempty"`
	RecencyBeta       []float64  `json:"c_coefficients,omitempty"`
	Reason            string     `json:"baseline_only_reason,omitempty"`
	Validation        Comparison `json:"validation"`
}

func (t Trial) check(round, prev *Round) error {
	ref := t.Training[0]
	p := round.Plan
	p.AsOf = ref.Plan.AsOf
	if p != ref.Plan || round.Study.ReviewBudget != ref.Study.ReviewBudget || round.Study.Horizon != ref.Study.Horizon {
		return errors.New("rounds must share the same deployment, lookback, gap, horizon and budget")
	}
	if round.Study.Snapshot == "" || !round.Complete {
		return errors.New("each round requires a bound review and a verified complete lookback")
	}
	if prev != nil {
		// Separate even the outcome window of one round from the lookback
		// of the next. No shared counts, split episodes or immature labels.
		start := round.Plan.AsOf - p.Window
		end := prev.Plan.AsOf + prev.Study.Horizon
		if start <= end || start-end < p.Gap || prev.Study.ReviewedAt >= round.Plan.AsOf {
			return errors.New("rounds overlap, lack the episode gap or use reviews unavailable at the next cutoff")
		}
	}
	return nil
}

// A rolling export may contain old rows. Only check IDs actually visible
// in this round, after the disjoint window check. In-window duplicates and
// correlated observations remain the responsibility of Build.
type calendar struct {
	last     *Round
	ids      map[string]owner
	sites    *heldSites
	reserved bool
}

type owner struct {
	round   *Round
	request string
}

func (c *calendar) advance(r *Round) error {
	for _, f := range r.Facts {
		if f.Started <= r.Plan.AsOf-r.Plan.Window || f.Started > r.Plan.AsOf || f.Available > r.Plan.AsOf {
			continue
		}
		if c.sites != nil {
			if err := c.sites.visit(f, c.reserved); err != nil {
				return err
			}
		}
		key := owner{r, f.RequestID}
		for _, id := range []string{f.RequestID, f.EvidenceID} {
			if id == "" {
				continue
			}
			if first, ok := c.ids[id]; ok && first != key {
				return errors.New("request or observation reused outside its original case")
			}
			c.ids[id] = key
		}
	}
	c.last = r
	return nil
}

func (t Trial) dataset(rounds []Round, timeline *calendar) ([][]sample, error) {
	if len(rounds) == 0 {
		return nil, errors.New("expected at least one round in each time split")
	}
	var data [][]sample
	for i := range rounds {
		frame := &rounds[i]
		if err := t.check(frame, timeline.last); err != nil {
			return nil, err
		}
		r, err := Build(frame.Plan, frame.Facts)
		if err != nil {
			return nil, err
		}
		if len(r.Ranking) < frame.Study.ReviewBudget || r.Quality != (Quality{Duplicates: r.Quality.Duplicates}) {
			return nil, errors.New("undersized or unreliable lookback; inspect the count baseline first")
		}
		if err := timeline.advance(frame); err != nil {
			return nil, err
		}
		labels, err := r.reviewed(frame.Study)
		if err != nil {
			return nil, err
		}
		data = append(data, samples(r, labels, t.HalfLife))
	}
	return data, nil
}

func assess(data [][]sample, budget int, beta []float64, decay bool) Metrics {
	var m Metrics
	var squareError float64
	for _, batch := range data {
		type prediction struct {
			z float64
			y outcome
		}
		preds := make([]prediction, len(batch))
		for i, row := range batch {
			preds[i].y = row.label
			if beta != nil {
				preds[i].z = row.vector(decay).dot(beta)
			}
		}
		if beta != nil {
			slices.SortStableFunc(preds, func(a, b prediction) int { return cmp.Compare(b.z, a.z) })
		}
		// Allocate slots before looking at labels. Unknown outcomes consume
		// their slot and may not be replaced by a lower-ranked known case.
		for i, p := range preds {
			m.record(p.y, i < budget)
			if beta == nil || p.y == unknown {
				continue
			}
			d := 1 / (1 + math.Exp(-p.z))
			if p.y == positive {
				d--
			}
			squareError += d * d
		}
	}
	m.rates()
	if n := m.TP + m.FP + m.FN + m.TN; beta != nil && n > 0 {
		b := squareError / float64(n)
		m.Brier = &b
	}
	return m
}

func (f Freeze) compare(data [][]sample, budget int) Comparison {
	c := Comparison{Count: assess(data, budget, nil, false)}
	if f.TypeBeta != nil {
		byType := assess(data, budget, f.TypeBeta, false)
		recency := assess(data, budget, f.RecencyBeta, true)
		c.Type, c.Recency = &byType, &recency
	}
	return c
}

// Freeze fits only on earlier, mature reviews. Validation never contributes
// to features or coefficients. The digest binds the protocol and both splits.
func (t Trial) Freeze() (Freeze, error) {
	return t.freeze(new(calendar))
}

func (t Trial) freeze(timeline *calendar) (Freeze, error) {
	if t.L2 <= 0 || math.IsNaN(t.L2) || math.IsInf(t.L2, 0) || t.HalfLife <= 0 || t.MinClass < 1 {
		return Freeze{}, errors.New("supply positive l2, half_life_us and min_per_class")
	}
	timeline.ids = make(map[string]owner)
	training, err := t.dataset(t.Training, timeline)
	if err != nil {
		return Freeze{}, err
	}
	validation, err := t.dataset(t.Validation, timeline)
	if err != nil {
		return Freeze{}, err
	}
	f := Freeze{Version: "episode-comparison/v1"}
	rows := slices.Concat(training...)
	for _, row := range rows {
		switch row.label {
		case positive:
			f.TrainingPositives++
		case negative:
			f.TrainingNegatives++
		default:
			f.TrainingUnknown++
		}
	}
	if min(f.TrainingPositives, f.TrainingNegatives) < t.MinClass {
		f.Reason = "insufficient_training_labels"
	} else {
		f.TypeBeta, err = fit(rows, false, t.L2)
		if err != nil {
			return Freeze{}, err
		}
		f.RecencyBeta, err = fit(rows, true, t.L2)
		if err != nil {
			return Freeze{}, err
		}
	}
	f.Validation = f.compare(validation, t.Training[0].Study.ReviewBudget)
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(struct {
		Trial Trial
		Fit   Freeze
	}{t, f}); err != nil {
		return Freeze{}, err
	}
	f.Digest = hex.EncodeToString(h.Sum(nil))
	return f, nil
}
