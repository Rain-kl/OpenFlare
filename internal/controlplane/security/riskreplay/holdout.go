// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"errors"
	"net/netip"
	"strings"
)

// Holdout supplies a sealed development trial and separately reviewed later
// windows. Optional reserved sites are evaluated separately, never pooled.
type Holdout struct {
	Trial  Trial   `json:"trial"`
	Frozen string  `json:"frozen_sha256"`
	Later  []Round `json:"later"`
	Sites  []Round `json:"reserved_sites,omitempty"`
}

// Result contains aggregate metrics, not an IP-to-score table or a rollout
// verdict. Missing site evidence is explicitly null.
type Result struct {
	Frozen  string      `json:"frozen_sha256"`
	Reason  string      `json:"baseline_only_reason,omitempty"`
	Budget  int         `json:"review_budget"`
	Horizon int64       `json:"horizon_us"`
	Later   Comparison  `json:"later"`
	Sites   *Comparison `json:"reserved_sites"`
}

// Continuations, missing reviews and disputes are never imputed in the main
// result. Show the two extreme assumptions without changing who was selected.
func sensitivity(m *Metrics) {
	if m == nil || m.UnknownSelected+m.UnknownOther == 0 {
		return
	}
	pos := Evaluation{TP: m.TP + m.UnknownSelected, FP: m.FP, FN: m.FN + m.UnknownOther, TN: m.TN}
	neg := Evaluation{TP: m.TP, FP: m.FP + m.UnknownSelected, FN: m.FN, TN: m.TN + m.UnknownOther}
	pos.rates()
	neg.rates()
	m.UnknownPositive = &pos
	m.UnknownNegative = &neg
}

func (f Freeze) test(data [][]sample, budget int) Comparison {
	c := f.compare(data, budget)
	sensitivity(&c.Count)
	sensitivity(c.Type)
	sensitivity(c.Recency)
	return c
}

// Reserved sites must be disjoint even for ordinary traffic. The exporter is
// responsible for resolving aliases and related operators before the split.
type heldSites struct {
	routes map[uint64]bool
	hosts  map[string]bool
	ips    map[netip.Addr]bool
}

func (h *heldSites) visit(f Fact, reserved bool) error {
	host := strings.ToLower(strings.TrimSuffix(f.CanonicalHost, "."))
	ip := f.IP.Unmap()
	if !reserved {
		h.routes[f.Site], h.hosts[host], h.ips[ip] = true, true, true
	} else if h.routes[f.Site] || h.hosts[host] || h.ips[ip] {
		return errors.New("reserved sites overlap an earlier route, host or normalized source")
	}
	return nil
}

// Compare reproduces the frozen result before opening either holdout. No
// coefficient, selected candidate or calibration may be supplied by the test.
func (h Holdout) Compare() (Result, error) {
	if h.Frozen == "" {
		return Result{}, errors.New("missing frozen trial digest")
	}
	var timeline calendar
	if len(h.Sites) > 0 {
		timeline.sites = &heldSites{make(map[uint64]bool), make(map[string]bool), make(map[netip.Addr]bool)}
	}
	f, err := h.Trial.freeze(&timeline)
	if err != nil {
		return Result{}, err
	}
	if f.Digest != h.Frozen {
		return Result{}, errors.New("frozen trial mismatch")
	}
	lastValidation := timeline.last
	later, err := h.Trial.dataset(h.Later, &timeline)
	if err != nil {
		return Result{}, err
	}
	budget := lastValidation.Study.ReviewBudget
	result := Result{Frozen: f.Digest, Reason: f.Reason, Budget: budget, Horizon: lastValidation.Study.Horizon, Later: f.test(later, budget)}
	if len(h.Sites) > 0 {
		// The later-time and site tests can run concurrently. Keep the ID
		// registry, but both calendars start after the validation cutoff.
		timeline.last, timeline.reserved = lastValidation, true
		sites, err := h.Trial.dataset(h.Sites, &timeline)
		if err != nil {
			return Result{}, err
		}
		c := f.test(sites, budget)
		result.Sites = &c
	}
	return result, nil
}
