// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/crowdsecurity/crowdsec/pkg/leakybucket"
	"github.com/crowdsecurity/crowdsec/pkg/pipeline"
	"github.com/expr-lang/expr"
	"github.com/hashicorp/golang-lru/v2/simplelru"
)

// CrowdSec Hub 28f057746e54e7f489ee25395de81e37513d739f,
// scenarios/crowdsecurity/http-probing.yaml, verbatim. See hub/LICENSE.
//
//go:embed hub/http-probing.yaml
var httpScenario string

const (
	// HTTPProbe is the pinned Hub observation, never an enforcement decision.
	HTTPProbe    = "crowdsecurity/http-probing"
	probeVersion = "0.5"
)

// ProbeCandidate is the status gate of the pinned scenario. Missing status
// is unknown rather than a negative. No other responses enter this detector.
func ProbeCandidate(status int32) bool {
	return status == 400 || status == 403 || status == 404
}

// CanInspectProbe admits only verified request projections with a complete path.
func CanInspectProbe(s logstore.RequestSignal) bool {
	return ProbeCandidate(s.StatusCode) && s.LegacyID == 0 && s.SiteRouteID != 0 && s.HTTPPath != "" &&
		s.StartedAtUnixUs > 0 && s.IP.IsValid() && s.Host != "" && s.NodeID != "" && len(s.RequestID) == 32
}

// From Hub parsers/s02-enrich/crowdsecurity/http-logs.yaml at the same
// revision. The input is already a request path, not a log line.
func staticResource(p string) bool {
	switch strings.ToUpper(path.Ext(p)) {
	case ".JPG", ".CSS", ".JS", ".JPEG", ".PNG", ".SVG", ".MAP", ".ICO", ".OTF", ".GIF", ".MP3", ".MP4", ".WOFF", ".WOFF2", ".TTF", ".EOT", ".WEBP", ".WAV", ".GZ", ".BROTLI", ".BVR", ".TS", ".BMP", ".AVIF", ".MJS", ".TGZ":
		return true
	}
	return false
}

// The upstream filter, grouping and distinct expression run on typed facts.
// The path is only a distinct key in this pinned rule: pass a digest so
// neither bucket metadata nor the alert carries request paths.
func probeGroup(f *leakybucket.BucketFactory, s logstore.RequestSignal, evt *pipeline.Event) (string, error) {
	evt.Meta["service"] = "http"
	evt.Meta["http_status"] = strconv.Itoa(int(s.StatusCode))
	evt.Meta["target_fqdn"] = s.Host
	evt.Parsed = map[string]string{"static_ressource": strconv.FormatBool(staticResource(s.HTTPPath))}
	env := map[string]any{"evt": evt}
	allowed, err := expr.Run(f.RunTimeFilter, env)
	if err != nil || allowed == false {
		return "", err
	}
	if allowed != true {
		return "", errors.New("invalid HTTP probe filter result")
	}
	group, err := expr.Run(f.RunTimeGroupBy, env)
	if err != nil {
		return "", err
	}
	key, ok := group.(string)
	if !ok || key == "" {
		return "", errors.New("invalid HTTP probe scope")
	}
	digest := sha256.Sum256([]byte(s.HTTPPath))
	evt.Meta["http_path"] = hex.EncodeToString(digest[:])
	return key, nil
}

type probeWindow struct {
	interval time.Duration
	pending  int
	muted    *simplelru.LRU[string, time.Time]
}

// Called under bucketInit. The embedded version's blackhole hook mutates
// shared factory state from bucket goroutines. Keep exactly its interval,
// but apply it on the bounded, single result owner in event time instead.
func newProbeWindow(f *leakybucket.BucketFactory) (*probeWindow, error) {
	if f == nil || f.Spec.Name != HTTPProbe || f.Spec.ScenarioVersion != probeVersion || f.Spec.Distinct != "evt.Meta.http_path" || f.RunTimeFilter == nil || f.RunTimeGroupBy == nil {
		return nil, errors.New("incomplete HTTP probe definition")
	}
	interval, err := time.ParseDuration(f.Spec.Blackhole)
	if err != nil {
		return nil, err
	}
	f.Spec.Blackhole = ""
	if err := f.LoadBucket(); err != nil {
		return nil, err
	}
	// The upstream distinct-expression cache must be initialized before
	// multiple bucket workers can access it.
	if err := new(leakybucket.UniqProcessor).OnBucketInit(f); err != nil {
		return nil, err
	}
	muted, err := simplelru.NewLRU[string, time.Time](maxBuckets, nil)
	return &probeWindow{interval: interval, muted: muted}, err
}

func (p *probeWindow) accept(key string, end time.Time) bool {
	if until, ok := p.muted.Get(key); ok && end.Before(until) {
		return false
	}
	p.muted.Add(key, end.Add(p.interval))
	return true
}
