// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
)

// Study is intentionally separate from the request input. Label adjudicators
// must not infer ground truth from the detector, an IP tag or a response code.
type Study struct {
	Deployment   string  `json:"deployment"`
	AsOf         int64   `json:"as_of_us"`
	Horizon      int64   `json:"horizon_us"`
	ReviewBudget int     `json:"review_budget"`
	ReviewedAt   int64   `json:"reviewed_at_us"`
	Snapshot     string  `json:"snapshot_sha256,omitempty"`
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

// Bind the reviewed cohort and protocol to the actual as-of inputs. Later
// arrivals not yet visible at the cutoff must not invalidate historical sheets.
func (r Report) binding(s Study) (string, error) {
	if s.Deployment != r.Plan.Deployment || s.AsOf != r.Plan.AsOf || s.Horizon <= 0 || s.AsOf+s.Horizon <= s.AsOf || s.ReviewBudget < 1 {
		return "", errors.New("review protocol does not match the snapshot")
	}
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(struct {
		Report  Report
		Horizon int64
		Budget  int
	}{r, s.Horizon, s.ReviewBudget}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// BlindSheet includes every eligible source, in address order rather than
// detection order. No ranking, counts, links or detector outcome is exposed.
func (r Report) BlindSheet(s Study) (Study, error) {
	if s.ReviewedAt != 0 || s.Snapshot != "" || len(s.Labels) != 0 {
		return Study{}, errors.New("blind review requires an unfilled protocol")
	}
	digest, err := r.binding(s)
	if err != nil {
		return Study{}, err
	}
	s.Snapshot = digest
	s.Labels = make([]Label, len(r.Ranking))
	for i, c := range r.Ranking {
		s.Labels[i] = Label{IP: c.IP, Outcome: "unknown"}
	}
	slices.SortFunc(s.Labels, func(a, b Label) int { return a.IP.Compare(b.IP) })
	return s, nil
}

type outcome int

const (
	unknown outcome = iota
	positive
	negative
)

func (s Study) classify(l Label) (outcome, error) {
	end := s.AsOf + s.Horizon
	if l.Outcome != "new_episode" && l.NewEpisodeStart != 0 {
		return unknown, errors.New("only a new episode can have a start time")
	}
	var y outcome
	switch l.Outcome {
	case "new_episode":
		if l.NewEpisodeStart > s.AsOf && l.NewEpisodeStart <= end {
			y = positive
		}
	case "verified_normal":
		y = negative
	case "unknown", "disputed", "":
		return unknown, nil
	default:
		return unknown, errors.New("unrecognized review outcome")
	}
	if !l.Independent || !l.Visible || s.ReviewedAt < end {
		return unknown, nil
	}
	return y, nil
}

func (r Report) reviewed(s Study) (map[netip.Addr]outcome, error) {
	digest, err := r.binding(s)
	if err != nil {
		return nil, err
	}
	if s.Snapshot != "" && s.Snapshot != digest {
		return nil, errors.New("review snapshot or protocol changed")
	}
	labels := make(map[netip.Addr]outcome, len(s.Labels))
	for _, l := range s.Labels {
		ip := l.IP.Unmap()
		if _, duplicate := labels[ip]; duplicate || !ip.IsValid() {
			return nil, errors.New("invalid or duplicate review address")
		}
		labels[ip], err = s.classify(l)
		if err != nil {
			return nil, err
		}
	}
	matched := 0
	for _, c := range r.Ranking {
		if _, ok := labels[c.IP]; ok {
			matched++
		}
	}
	if matched != len(labels) {
		return nil, errors.New("review address outside the snapshot cohort")
	}
	return labels, nil
}

func (m *Evaluation) record(y outcome, selected bool) {
	switch {
	case y == positive:
		if selected {
			m.TP++
		} else {
			m.FN++
		}
	case y == negative:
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

func (m *Evaluation) rates() {
	m.Precision = ratio(m.TP, m.TP+m.FP)
	m.Recall = ratio(m.TP, m.TP+m.FN)
	m.FalsePositiveRate = ratio(m.FP, m.FP+m.TN)
}

// Evaluate requires an explicit prediction horizon and top-K budget.
// A continuation, censored period or immature label cannot earn credit.
func (r Report) Evaluate(study Study) (Evaluation, error) {
	labels, err := r.reviewed(study)
	if err != nil {
		return Evaluation{}, err
	}
	var m Evaluation
	for i, c := range r.Ranking {
		m.record(labels[c.IP], i < study.ReviewBudget)
	}
	m.rates()
	return m, nil
}
