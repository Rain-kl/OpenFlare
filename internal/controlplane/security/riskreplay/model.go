// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"errors"
	"math"
	"net/netip"
	"slices"

	"gonum.org/v1/gonum/optimize"
)

// Each segment belongs to exactly one class. An already-visible temporal
// annotation changes its class, not its multiplicity. Exposure duration is
// constant: only complete lookbacks of the same length qualify for trials.
type features [4]float64 // intercept, rule only, repeated rule, request volume

type sample struct {
	raw, aged features
	label     outcome
}

func samples(r Report, labels map[netip.Addr]outcome, halfLife int64) []sample {
	index := make(map[netip.Addr]int, len(r.Ranking))
	rows := make([]sample, len(r.Ranking))
	for i, c := range r.Ranking {
		index[c.IP] = i
		x := features{1, 0, 0, math.Log1p(float64(c.Requests))}
		rows[i] = sample{x, x, labels[c.IP]}
	}
	const ruleOnly, repeated = 1, 2
	for _, e := range r.Episodes {
		k := ruleOnly
		if slices.ContainsFunc(e.Links, func(l Link) bool { return l.EvidenceID != "" }) {
			k = repeated
		}
		row := &rows[index[e.IP]]
		row.raw[k]++
		row.aged[k] += math.Exp2(-float64(r.Plan.AsOf-e.End) / float64(halfLife))
	}
	for i := range rows {
		for k := ruleOnly; k <= repeated; k++ {
			rows[i].raw[k] = math.Log1p(rows[i].raw[k])
			rows[i].aged[k] = math.Log1p(rows[i].aged[k])
		}
	}
	return rows
}

func (s sample) vector(decay bool) features {
	if decay {
		return s.aged
	}
	return s.raw
}

func (x features) dot(beta []float64) float64 {
	var z float64
	for i, v := range x {
		z += v * beta[i]
	}
	return z
}

// Mean logistic loss plus L2 on the slopes only. Unknown outcomes never
// become negative examples. The log-sum-exp form is stable for either sign.
func loss(rows []sample, decay bool, l2 float64, beta, grad []float64) float64 {
	clear(grad)
	var cost, n float64
	for _, row := range rows {
		if row.label == unknown {
			continue
		}
		n++
		sign := 1.0
		if row.label == negative {
			sign = -1
		}
		x := row.vector(decay)
		margin := sign * x.dot(beta)
		cost += max(0, -margin) + math.Log1p(math.Exp(-math.Abs(margin)))
		if grad != nil {
			d := -sign / (1 + math.Exp(margin))
			for i, v := range x {
				grad[i] += d * v
			}
		}
	}
	cost /= n
	for i, b := range beta {
		if grad != nil {
			grad[i] /= n
		}
		if i > 0 {
			cost += 0.5 * l2 * b * b
			if grad != nil {
				grad[i] += l2 * b
			}
		}
	}
	return cost
}

func fit(rows []sample, decay bool, l2 float64) ([]float64, error) {
	problem := optimize.Problem{
		Func: func(b []float64) float64 { return loss(rows, decay, l2, b, nil) },
		Grad: func(g, b []float64) { loss(rows, decay, l2, b, g) },
	}
	settings := &optimize.Settings{GradientThreshold: 1e-8, MajorIterations: 500}
	result, err := optimize.Minimize(problem, make([]float64, len(features{})), settings, &optimize.BFGS{})
	if err != nil {
		return nil, err
	}
	if result.Status.Err() != nil || math.IsNaN(result.F) || math.IsInf(result.F, 0) {
		return nil, errors.New("candidate fit did not converge")
	}
	return result.X, nil
}
