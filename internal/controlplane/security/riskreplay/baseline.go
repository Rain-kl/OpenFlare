// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package riskreplay reconstructs a read-only review queue at an explicit
// observation cutoff. It has no access to online scores, groups or policies.
package riskreplay

import (
	"cmp"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Plan contains experiment inputs, not production defaults. Windows are UTC
// microseconds, matching the durable request and observation timestamps.
type Plan struct {
	Deployment string `json:"deployment"`
	AsOf       int64  `json:"as_of_us"`
	Window     int64  `json:"window_us"`
	Gap        int64  `json:"gap_us"`
}

// Fact is an export of a committed request or a linked observation of that
// request. CanonicalHost must be resolved from the verified site at the time
// of the request. Do not project today's alias mapping onto older requests.
type Fact struct {
	Deployment    string     `json:"deployment"`
	RequestID     string     `json:"request_id"`
	Site          uint64     `json:"site_route_id"`
	CanonicalHost string     `json:"canonical_host"`
	IP            netip.Addr `json:"remote_addr"`
	Origin        string     `json:"client_ip_source"`
	Started       int64      `json:"started_at_us"`
	Available     int64      `json:"available_at_us"`
	Kind          string     `json:"kind"`
	Version       string     `json:"version,omitempty"`
	EvidenceID    string     `json:"evidence_id,omitempty"`
}

// Quality tallies exclusions and limitations, never negative evidence.
type Quality struct {
	MissingID    int `json:"missing_id"`
	MissingTime  int `json:"missing_time"`
	InvalidScope int `json:"invalid_scope"`
	Duplicates   int `json:"duplicates"`
	Conflicts    int `json:"conflicting_requests"`
	Incomplete   int `json:"incomplete"`
	Unlinked     int `json:"unlinked_observations"`
}

// Candidate counts are review ordering keys. Zero episodes does not mean
// zero risk or complete observation. All eligible sources remain visible.
type Candidate struct {
	IP       netip.Addr `json:"remote_addr"`
	Requests int        `json:"requests"`
	Episodes int        `json:"episodes"`
	Last     int64      `json:"last_evidence_us,omitempty"`
}

// Episode groups adjacent effective decisions in one verified origin.
type Episode struct {
	IP    netip.Addr `json:"remote_addr"`
	Site  uint64     `json:"site_route_id"`
	Host  string     `json:"canonical_host"`
	Start int64      `json:"first_us"`
	End   int64      `json:"last_us"`
	Links []Link     `json:"links"`
}

// Link identifies a request and its rule release. A temporal observation
// explains the same request, not a second contribution.
type Link struct {
	Started           int64  `json:"started_at_us"`
	Available         int64  `json:"available_at_us"`
	ScenarioAvailable int64  `json:"scenario_available_us,omitempty"`
	RequestID         string `json:"request_id"`
	RuleVersion       string `json:"rule_version"`
	EvidenceID        string `json:"evidence_id,omitempty"`
	ScenarioVersion   string `json:"scenario_version,omitempty"`
}

// Report is a reproducible as-of count baseline, never a risk score.
type Report struct {
	Plan     Plan        `json:"plan"`
	Model    string      `json:"model"`
	Quality  Quality     `json:"quality"`
	Ranking  []Candidate `json:"ranking"`
	Episodes []Episode   `json:"episodes"`
}

var (
	requestID  = regexp.MustCompile("^[0-9a-f]{32}$")
	evidenceID = regexp.MustCompile("^[0-9a-f]{64}$")
)

const (
	primaryRule  = "effective_attack_rule"
	repeatedRule = "openflare/repeated-attack-rule"
	rate         = "openflare/repeated-429"
)

// Each request may have a base event and one independently delivered
// superseding annotation. Time of arrival is not part of the content key.
type observation struct {
	request, annotation Fact
	conflict            bool
	duplicates          int
}

func (o *observation) merge(f Fact, q *Quality) {
	if o.conflict {
		return
	}

	dst := &o.request
	if f.Kind == repeatedRule || f.Kind == rate {
		dst = &o.annotation
	}
	if dst.Kind != "" {
		dst.Available = min(f.Available, dst.Available)
		f.Available = dst.Available
	}
	switch {
	case dst.Kind == "":
		*dst = f
	case *dst == f:
		o.duplicates++
	default:
		o.conflict = true
		q.Conflicts++
	}
}

func (p Plan) normalize(f *Fact, q *Quality) bool {
	f.IP = f.IP.Unmap()
	f.CanonicalHost = strings.ToLower(strings.TrimSuffix(f.CanonicalHost, "."))
	switch {
	case f.Started > p.AsOf || f.Available > p.AsOf:
		return false
	case f.Started <= 0 || f.Available < f.Started:
		q.MissingTime++
	case !requestID.MatchString(f.RequestID) || f.RequestID == "00000000000000000000000000000000":
		q.MissingID++
	case !f.IP.IsGlobalUnicast() || f.IP.IsPrivate() || f.IP.Zone() != "" || f.Site == 0 || f.CanonicalHost == "" || len(f.CanonicalHost) > 253 || (f.Origin != "trusted_proxy" && f.Origin != "peer"):
		q.InvalidScope++
	default:
		return true
	}
	return false
}

func validKind(f Fact) bool {
	switch f.Kind {
	case primaryRule:
		return f.Version != "" && f.EvidenceID == ""
	case "ordinary", "incomplete":
		return f.EvidenceID == ""
	case rate, repeatedRule:
		return f.Version != "" && evidenceID.MatchString(f.EvidenceID)
	default:
		return false
	}
}

func (o observation) resolve(q *Quality) (Fact, Link, bool) {
	f, a := o.request, o.annotation
	if o.conflict {
		return Fact{}, Link{}, false
	}
	if f.Kind == "" {
		q.Unlinked++
		return Fact{}, Link{}, false
	}
	link := Link{RequestID: f.RequestID, RuleVersion: f.Version, Started: f.Started, Available: f.Available}
	if a.Kind != "" {
		if a.IP != f.IP || a.Started != f.Started || a.Site != f.Site || a.CanonicalHost != f.CanonicalHost || a.Origin != f.Origin || (a.Kind == repeatedRule) != (f.Kind == primaryRule) {
			q.Conflicts++
			return Fact{}, Link{}, false
		}
		link.ScenarioAvailable = a.Available
		link.EvidenceID = a.EvidenceID
		link.ScenarioVersion = a.Version
	}
	q.Duplicates += o.duplicates
	if f.Kind == "incomplete" {
		q.Incomplete++
	}
	return f, link, true
}

// Build recomputes the complete fixed input prefix. Late rows can bridge
// earlier episodes; replacing the result, rather than adding counters, also
// makes restart/retry and a different batch arrival order equivalent.
func Build(p Plan, rows []Fact) (Report, error) {
	if p.Deployment == "" || p.Gap <= 0 || p.Window <= 0 || p.AsOf <= p.Window {
		return Report{}, errors.New("deployment, cutoff, lookback and episode gap must be explicit and valid")
	}
	r := Report{Plan: p, Model: "independent-episodes/v1", Ranking: []Candidate{}, Episodes: []Episode{}}
	grouped := make(map[string]*observation)
	for _, f := range rows {
		if f.Deployment != p.Deployment {
			return Report{}, errors.New("snapshot mixes deployment scopes")
		}
		if !p.normalize(&f, &r.Quality) {
			continue
		}
		if !validKind(f) {
			return Report{}, errors.New("unsupported observation or missing provenance")
		}
		if grouped[f.RequestID] == nil {
			grouped[f.RequestID] = new(observation)
		}
		grouped[f.RequestID].merge(f, &r.Quality)
	}
	r.rank(grouped)
	return r, nil
}

type scopedSite struct {
	ip   netip.Addr
	site uint64
	host string
}

func (r *Report) rank(grouped map[string]*observation) {
	type hit struct {
		scope scopedSite
		at    int64
		link  Link
	}
	var hits []hit
	byIP := make(map[netip.Addr]*Candidate)
	for _, o := range grouped {
		f, link, ok := o.resolve(&r.Quality)
		if !ok || f.Started <= r.Plan.AsOf-r.Plan.Window {
			continue
		}
		if byIP[f.IP] == nil {
			byIP[f.IP] = &Candidate{IP: f.IP}
		}
		byIP[f.IP].Requests++
		if f.Kind == primaryRule {
			hits = append(hits, hit{scopedSite{f.IP, f.Site, f.CanonicalHost}, f.Started, link})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.link.RequestID, b.link.RequestID))
	})
	latest := make(map[scopedSite]int)
	for _, h := range hits {
		c := byIP[h.scope.ip]
		i, ok := latest[h.scope]
		if !ok || h.at-r.Episodes[i].End >= r.Plan.Gap {
			i = len(r.Episodes)
			latest[h.scope] = i
			c.Episodes++
			r.Episodes = append(r.Episodes, Episode{IP: c.IP, Site: h.scope.site, Host: h.scope.host, Start: h.at})
		}
		c.Last = h.at
		e := &r.Episodes[i]
		e.End = h.at
		e.Links = append(e.Links, h.link)
	}
	for _, c := range byIP {
		r.Ranking = append(r.Ranking, *c)
	}
	slices.SortFunc(r.Ranking, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(b.Episodes, a.Episodes), cmp.Compare(b.Last, a.Last), a.IP.Compare(b.IP))
	})
}
