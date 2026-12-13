// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/crowdsecurity/crowdsec/pkg/pipeline"
)

const maxLinks = 16

// Evidence carries facts only. RequestIDs is the bounded tail retained by
// the detector, not a claim of complete coverage of all Count observations.
type Evidence struct {
	NodeID      string
	ID          string
	SiteRouteID uint64
	Host        string
	IP          netip.Addr
	Scenario    string
	Version     string
	StartedAt   time.Time
	EndedAt     time.Time
	Count       int32
	RequestIDs  []string
	Unverified  bool
	pairCount   int // Completed rounds for review; not a new wire or storage field.
}

func reportMatches(event pipeline.Event, scope bucketScope) bool {
	r := event.Overflow
	a := r.Alert
	if event.Type != pipeline.OVFLW || event.Whitelisted || r.Whitelisted || len(r.APIAlerts) != 1 || a == nil ||
		a.Simulated == nil || *a.Simulated || a.Source == nil || a.Source.IP != scope.ip.String() {
		return false
	}
	// The pinned Hub scenario carries advisory flags. Keep its observation
	// only: never replay its overflow and never translate it into an action.
	if scope.scenario == HTTPProbe {
		if scope.route == 0 || scope.version != probeVersion {
			return false
		}
	} else if r.Reprocess || a.Remediation {
		return false
	}
	return a.Scenario != nil && *a.Scenario == scope.scenario && a.ScenarioVersion != nil && *a.ScenarioVersion == scope.version
}

func normalize(event pipeline.Event, scope bucketScope) (Evidence, bool) {
	if !reportMatches(event, scope) {
		return Evidence{}, false
	}
	a := event.Overflow.Alert
	if a.StartAt == nil || a.StopAt == nil || a.Capacity == nil || a.EventsCount == nil || *a.EventsCount <= *a.Capacity || *a.Capacity <= 0 {
		return Evidence{}, false
	}
	start, err := time.Parse(time.RFC3339Nano, *a.StartAt)
	if err != nil {
		return Evidence{}, false
	}
	end, err := time.Parse(time.RFC3339Nano, *a.StopAt)
	if err != nil || end.Before(start) || end.IsZero() {
		return Evidence{}, false
	}
	e := Evidence{Host: scope.host, SiteRouteID: scope.route, IP: scope.ip, Scenario: scope.scenario, Version: scope.version, StartedAt: start.UTC(), EndedAt: end.UTC(), Count: *a.EventsCount}
	if !e.attachIDs(event) {
		return Evidence{}, false
	}
	// Retry identity belongs to the triggering request, not a process ID,
	// arrival order, queue length or randomly generated upstream bucket UUID.
	e.identify()
	return e, true
}

func (e *Evidence) identify() {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s/%s/%d/%s/%s/%s", e.Scenario, e.Version, e.SiteRouteID, e.Host, e.IP, e.RequestIDs[len(e.RequestIDs)-1]))
	e.ID = hex.EncodeToString(sum[:])
}

func (e *Evidence) attachIDs(event pipeline.Event) bool {
	items := event.Overflow.Alert.Events
	if len(items) < 2 || len(items) > maxLinks || len(items) > int(e.Count) {
		return false
	}
	last := e.StartedAt
	for _, item := range items {
		if item == nil || item.Timestamp == nil {
			return false
		}
		t, err := time.Parse(time.RFC3339Nano, *item.Timestamp)
		if err != nil || t.Before(last) || t.After(e.EndedAt) {
			return false
		}
		last = t
		var id, ip, node string
		for _, pair := range item.Meta {
			if pair == nil {
				continue
			}
			switch pair.Key {
			case "node_id":
				node = pair.Value
			case "request_id":
				id = pair.Value
			case "source_ip":
				ip = pair.Value
			}
		}
		if node == "" || ip != e.IP.String() || len(id) != 32 || slices.Contains(e.RequestIDs, id) {
			return false
		}
		e.NodeID = node
		e.RequestIDs = append(e.RequestIDs, id)
	}
	return last.Equal(e.EndedAt)
}
