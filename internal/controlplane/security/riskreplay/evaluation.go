// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"errors"
	"net/netip"
)

// Study is intentionally separate from the request input. Label adjudicators
// must not infer ground truth from the detector, an IP tag or a response code.
type Study struct {
	Deployment   string  `json:"deployment"`
	AsOf         int64   `json:"as_of_us"`
	Horizon      int64   `json:"horizon_us"`
	ReviewBudget int     `json:"review_budget"`
	ReviewedAt   int64   `json:"reviewed_at_us"`
	Labels       []Label `json:"labels"`
}

// Label is an independent review result, not a detection outcome.
type Label struct {
	IP              netip.Addr `json:"remote_addr"`
	Independent     bool       `json:"independent"`
	Visible         bool       `json:"fully_observed"`
	Outcome         string     `json:"outcome"`
	NewEpisodeStart int64      `json:"episode_start_us,omitempty"`
}

// Evaluation describes the reviewed sample only. It is not an estimate for
// the full deployment. Undefined proportions are null, not zero.
type Evaluation struct {
	TP                int      `json:"tp"`
	FP                int      `json:"fp"`
	FN                int      `json:"fn"`
	TN                int      `json:"tn"`
	UnknownSelected   int      `json:"unknown_selected"`
	UnknownOther      int      `json:"unknown_other"`
	Precision         *float64 `json:"precision"`
	Recall            *float64 `json:"recall"`
	FalsePositiveRate *float64 `json:"false_positive_rate"`
}

func ratio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	f := float64(n) / float64(d)
	return &f
}

func (m *Evaluation) record(l Label, selected, mature bool, start, end int64) {
	observed := l.Independent && l.Visible && mature
	switch {
	case observed && l.Outcome == "new_episode" && l.NewEpisodeStart > start && l.NewEpisodeStart <= end:
		if selected {
			m.TP++
		} else {
			m.FN++
		}
	case observed && l.Outcome == "verified_normal" && l.NewEpisodeStart == 0:
		if selected {
			m.FP++
		} else {
			m.TN++
		}
	case selected:
		m.UnknownSelected++
	default:
		m.UnknownOther++
	}
}

// Evaluate requires an explicit prediction horizon and top-K budget.
// A continuation, censored period or immature label cannot earn credit.
func (r Report) Evaluate(study Study) (Evaluation, error) {
	end := r.Plan.AsOf + study.Horizon
	if study.Deployment != r.Plan.Deployment || study.AsOf != r.Plan.AsOf || end <= r.Plan.AsOf || study.Horizon <= 0 || study.ReviewBudget < 1 {
		return Evaluation{}, errors.New("review protocol does not match the snapshot")
	}
	labels := make(map[netip.Addr]Label)
	for _, l := range study.Labels {
		ip := l.IP.Unmap()
		if _, duplicate := labels[ip]; duplicate || !ip.IsValid() {
			return Evaluation{}, errors.New("invalid or duplicate review address")
		}
		labels[ip] = l
	}
	var m Evaluation
	for i, c := range r.Ranking {
		l := labels[c.IP]
		delete(labels, c.IP)
		m.record(l, i < study.ReviewBudget, study.ReviewedAt >= end, r.Plan.AsOf, end)
	}
	if len(labels) > 0 {
		return Evaluation{}, errors.New("review address outside the snapshot cohort")
	}
	m.Precision = ratio(m.TP, m.TP+m.FP)
	m.Recall = ratio(m.TP, m.TP+m.FN)
	m.FalsePositiveRate = ratio(m.FP, m.FP+m.TN)
	return m, nil
}
