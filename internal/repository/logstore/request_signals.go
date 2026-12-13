// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"net/netip"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// RoutinePathRunes is the capture limit of a non-WAF request log. Reaching
// it leaves completeness unknown even if the historical SQL prefix is longer.
const RoutinePathRunes = 100

// RequestSignal is a value projection, never a reference to a request, its
// audit JSON, or an optional attachment. Rule facts refer to the primary
// decision only; an observation elsewhere in the graph did not cause a block.
type RequestSignal struct {
	NodeID          string
	Host            string
	SiteRouteID     uint64
	IP              netip.Addr
	RequestID       string
	StartedAtUnixUs int64
	StatusCode      int32
	AttackRule      bool
	// Path is a bounded prefix without query or fragment. Never persisted in evidence.
	Path string
	// HTTPPath preserves case for distinct matching only when the entire
	// path fits the common live and historical projection.
	HTTPPath string
	// Historical rows without a trustworthy identity are only used for aggregate review.
	LegacyID uint64
}

// RequestSignals is a lossy, single-consumer tap on first committed writes.
// The writer outlives individual consumers; the channel is never closed.
type RequestSignals struct {
	input   chan RequestSignal
	dropped atomic.Uint64
	paused  atomic.Bool
}

// NewRequestSignals sets the maximum number of queued request summaries.
func NewRequestSignals(size int) *RequestSignals {
	return &RequestSignals{input: make(chan RequestSignal, size)}
}

// Input exposes only the receiving side to the detector.
func (q *RequestSignals) Input() <-chan RequestSignal { return q.input }

// Dropped counts signals missed due to a full queue, not failed log writes.
func (q *RequestSignals) Dropped() uint64 { return q.dropped.Load() }

// Pause stops accepting live summaries while the detector is disabled.
func (q *RequestSignals) Pause(paused bool) { q.paused.Store(paused) }

func (q *RequestSignals) offer(rows []m.NodeAccessLog) {
	if q == nil || q.paused.Load() {
		return
	}
	for i := range rows {
		s, ok := ProjectRequest(&rows[i])
		if !ok {
			continue
		}
		select {
		case q.input <- s:
		default:
			q.dropped.Add(1)
		}
	}
}

// ProjectRequest validates identity separately from optional site attribution.
func ProjectRequest(r *m.NodeAccessLog) (RequestSignal, bool) {
	return project(r, false)
}

// ProjectStored also accepts incomplete historic records for scan review. Never
// manufacture a request ID, a trusted origin or a site for these records.
func ProjectStored(r *m.NodeAccessLog) (RequestSignal, bool) {
	return project(r, true)
}

func project(r *m.NodeAccessLog, history bool) (RequestSignal, bool) {
	const maxHostLen, maxNodeLen = 253, 64
	host := strings.ToLower(strings.TrimSuffix(r.Host, "."))
	ip, err := netip.ParseAddr(r.RemoteAddr)
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() ||
		r.NodeID == "" || len(r.NodeID) > maxNodeLen || host == "" || len(host) > maxHostLen {
		return RequestSignal{}, false
	}
	s := RequestSignal{NodeID: r.NodeID, Host: host, IP: ip, RequestID: r.RequestID, StartedAtUnixUs: r.StartedAtUnixUs, StatusCode: r.StatusCode, SiteRouteID: r.SiteRouteID}
	if !validScope(r) || !validIdentity(r) {
		return RequestSignal{}, false
	}
	s.Path, s.HTTPPath = candidatePath(r)
	if s.RequestID == "" || s.StartedAtUnixUs == 0 || r.ClientIPSource == "" {
		if !history || r.ID == 0 || s.Path == "" || r.LoggedAt.UnixMicro() <= 0 {
			return RequestSignal{}, false
		}
		s.LegacyID = r.ID
		if s.StartedAtUnixUs == 0 {
			s.StartedAtUnixUs = r.LoggedAt.UnixMicro()
		}
		return s, true
	}
	s.AttackRule = s.SiteRouteID != 0 && primaryAttackRule(r)
	return s, true
}

func candidatePath(r *m.NodeAccessLog) (string, string) {
	const maxPath = 256
	if r.StatusCode < 400 || r.StatusCode >= 500 {
		return "", ""
	}
	path := r.Path[:min(len(r.Path), maxPath)]
	if end := strings.IndexAny(path, "?#"); end >= 0 {
		path = path[:end]
	}
	path = strings.Clone(path)
	normalized := strings.ToLower(path)
	// The SQL projection cannot tell exact-boundary from truncated rows.
	if len(path) >= maxPath || !strings.HasPrefix(path, "/") || !utf8.ValidString(path) ||
		r.WAFAction == "" && len(path) >= RoutinePathRunes && utf8.RuneCountInString(path) >= RoutinePathRunes {
		return normalized, ""
	}
	return normalized, path
}

func validScope(r *m.NodeAccessLog) bool {
	if r.SiteRouteID == 0 {
		return r.SiteReleaseSequence == 0 && r.SitePayloadChecksum == ""
	}
	return r.SiteReleaseSequence > 0 && deliveryDigest.MatchString(r.SitePayloadChecksum)
}

// Missing fields may qualify for historical review. Reject invalid values
// even when the fallback for incomplete records is enabled.
func validIdentity(r *m.NodeAccessLog) bool {
	return (r.RequestID == "" || deliveryID.MatchString(r.RequestID) && r.RequestID != "00000000000000000000000000000000") &&
		(r.ClientIPSource == "" || r.ClientIPSource == "peer" || r.ClientIPSource == "trusted_proxy") &&
		r.StartedAtUnixUs >= 0 && r.StartedAtUnixUs <= r.LoggedAt.UnixMicro()
}

func primaryAttackRule(r *m.NodeAccessLog) bool {
	const blocked = "blocked"
	if r.WAFAction != blocked || r.DetectionsTruncated != 0 || len(r.SecurityEvents) == 0 || int(r.DetectionCount) != len(r.SecurityEvents) {
		return false
	}
	e := r.SecurityEvents[0]
	if e.Reason != "attack_protection" || e.RuleID == nil || *e.RuleID == 0 {
		return false
	}
	if e.RuleLevel == "hard_block" || e.RuleLevel == "enabled" {
		return true
	}
	// A preset label alone never proves a block. Require the Edge fact
	// and a recorded block response; historical rows have no such proof.
	return m.IsAttackPreset(e.RuleLevel) && e.EffectiveAttackRule != nil && *e.EffectiveAttackRule &&
		r.StatusCode >= 400 && r.StatusCode <= 599
}
