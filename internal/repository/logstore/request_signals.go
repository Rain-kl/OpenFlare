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
	PolicyBlocked   bool // WAF response without a confirmed primary attack rule.
	// Path holds a bounded 4xx path prefix (original case, without query or
	// fragment) for distinct target counting. Never persisted in evidence.
	Path string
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

// ProjectRequest validates identity, scope attribution and path projection.
func ProjectRequest(r *m.NodeAccessLog) (RequestSignal, bool) {
	const maxHostLen, maxNodeLen = 253, 64
	host := strings.ToLower(strings.TrimSuffix(r.Host, "."))
	ip, err := netip.ParseAddr(r.RemoteAddr)
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() ||
		r.NodeID == "" || len(r.NodeID) > maxNodeLen || host == "" || len(host) > maxHostLen {
		return RequestSignal{}, false
	}
	if !validScope(r) || !validIdentity(r) || r.RequestID == "" || r.StartedAtUnixUs == 0 || r.ClientIPSource == "" {
		return RequestSignal{}, false
	}
	attack := r.SiteRouteID != 0 && primaryAttackRule(r)
	return RequestSignal{
		NodeID:          r.NodeID,
		Host:            host,
		SiteRouteID:     r.SiteRouteID,
		IP:              ip,
		RequestID:       r.RequestID,
		StartedAtUnixUs: r.StartedAtUnixUs,
		StatusCode:      r.StatusCode,
		AttackRule:      attack,
		PolicyBlocked:   r.WAFAction == "blocked" && !attack,
		Path:            candidatePath(r),
	}, true
}

func candidatePath(r *m.NodeAccessLog) string {
	const maxPath = 256
	if r.StatusCode < 400 || r.StatusCode >= 500 {
		return ""
	}
	path := r.Path
	if end := strings.IndexAny(path, "?#"); end >= 0 {
		path = path[:end]
	}
	path, valid := trimUTF8Prefix(path, maxPath)
	if !valid || !strings.HasPrefix(path, "/") {
		return ""
	}
	return strings.Clone(path)
}

func trimUTF8Prefix(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, utf8.ValidString(s)
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	prefix := s[:cut]
	return prefix, utf8.ValidString(prefix)
}

func validScope(r *m.NodeAccessLog) bool {
	if r.SiteRouteID == 0 {
		return r.SiteReleaseSequence == 0 && r.SitePayloadChecksum == ""
	}
	return r.SiteReleaseSequence > 0 && deliveryDigest.MatchString(r.SitePayloadChecksum)
}

// validIdentity enforces well-formed request context fields.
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
