// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/crowdsecurity/crowdsec/pkg/csconfig"
	"github.com/crowdsecurity/crowdsec/pkg/cwhub"
	"github.com/crowdsecurity/crowdsec/pkg/leakybucket"
	"github.com/crowdsecurity/crowdsec/pkg/pipeline"
	"github.com/expr-lang/expr"
	"github.com/hashicorp/golang-lru/v2/simplelru"
)

const (
	AttackRuleBurst = "openflare/repeated-attack-rule"
	RateLimitBurst  = "openflare/repeated-429"
	scenarioVersion = "1.0"
)

//go:embed scenarios.yaml
var scenarios string

type scenarioSpec struct {
	body    string
	version string
}

type bucketScope struct {
	route    uint64
	host     string
	ip       netip.Addr
	scenario string
	expires  time.Time
	inputs   int
	version  string
}

type engine struct {
	evicted   func()
	factories map[string]*leakybucket.BucketFactory
	order     []string
	cooldowns map[string]time.Duration
	muted     *simplelru.LRU[string, time.Time]
	store     *leakybucket.BucketStore
	results   <-chan pipeline.Event
	active    map[string]bucketScope
	pending   int
	emit      func(Evidence)
}

// CrowdSec v1.8.3 uses a package-global rand.Rand for factory names and
// bucket UUIDs. Serialize only construction across live and replay workers.
var bucketInit sync.Mutex

func loadEngine(emit func(Evidence)) (*engine, error) {
	return loadScenarios([]scenarioSpec{{body: scenarios, version: scenarioVersion}}, emit)
}

func loadProbingEngine(emit func(Evidence)) (*engine, error) {
	return loadScenarios([]scenarioSpec{
		{body: httpScenario, version: probeVersion},
		{body: probingScenarios, version: scenarioVersion},
	}, emit)
}

func writeTempScenario(body string) (string, error) {
	f, err := os.CreateTemp("", "openflare-scenarios-*.yaml")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, werr := f.WriteString(body); werr != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", werr
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(name)
		return "", cerr
	}
	return name, nil
}

// loadScenarios compiles declarative CrowdSec YAML specs, disables upstream's
// race-prone BlackholeProcessor in favor of event-time cooldowns on the single
// result owner, and pre-initializes distinct expression caches under lock.
func loadScenarios(specs []scenarioSpec, emit func(Evidence)) (_ *engine, err error) {
	items := make([]*cwhub.Item, 0, len(specs))
	var temps []string
	defer func() {
		for _, name := range temps {
			err = errors.Join(err, os.Remove(name))
		}
	}()
	for _, spec := range specs {
		name, terr := writeTempScenario(spec.body)
		if terr != nil {
			return nil, terr
		}
		temps = append(temps, name)
		items = append(items, &cwhub.Item{State: cwhub.ItemState{LocalPath: name, LocalVersion: spec.version}})
	}
	bucketInit.Lock()
	defer bucketInit.Unlock()
	holders, results, err := leakybucket.LoadBuckets(&csconfig.CrowdsecServiceCfg{}, &cwhub.Hub{}, items, false)
	if err != nil {
		return nil, err
	}
	muted, err := simplelru.NewLRU[string, time.Time](maxBuckets, nil)
	if err != nil {
		return nil, err
	}
	e := &engine{
		factories: make(map[string]*leakybucket.BucketFactory, len(holders)),
		order:     make([]string, 0, len(holders)),
		cooldowns: make(map[string]time.Duration, len(holders)),
		muted:     muted,
		store:     leakybucket.NewBucketStore(),
		results:   results,
		active:    make(map[string]bucketScope),
		emit:      emit,
	}
	for i := range holders {
		f := &holders[i]
		if f.RunTimeFilter == nil || f.RunTimeGroupBy == nil {
			return nil, errors.New("incomplete declarative scenario definition: " + f.Spec.Name)
		}
		if f.Spec.Blackhole != "" {
			interval, perr := time.ParseDuration(f.Spec.Blackhole)
			if perr != nil {
				return nil, perr
			}
			e.cooldowns[f.Spec.Name] = interval
			f.Spec.Blackhole = ""
			if lerr := f.LoadBucket(); lerr != nil {
				return nil, lerr
			}
		}
		if f.Spec.Distinct != "" {
			if f.Spec.Distinct != "evt.Meta.http_path" {
				return nil, errors.New("unsupported distinct key: " + f.Spec.Distinct)
			}
			if uerr := new(leakybucket.UniqProcessor).OnBucketInit(f); uerr != nil {
				return nil, uerr
			}
		}
		e.factories[f.Spec.Name] = f
		e.order = append(e.order, f.Spec.Name)
	}
	slices.Sort(e.order)
	return e, nil
}

func signalKind(s logstore.RequestSignal) string {
	if s.AttackRule {
		return "attack_rule"
	}
	return "http"
}

func newEvent(s logstore.RequestSignal, at time.Time, f *leakybucket.BucketFactory) (*pipeline.Event, bool) {
	if f.Spec.Distinct != "" && s.Path == "" {
		return nil, false
	}
	meta := map[string]string{
		"service":     "http",
		"source_ip":   s.IP.String(),
		"target_fqdn": s.Host,
		"request_id":  s.RequestID,
		"node_id":     s.NodeID,
		"http_status": strconv.Itoa(int(s.StatusCode)),
		"site_routed": strconv.FormatBool(s.SiteRouteID != 0),
		"signal_kind": signalKind(s),
	}
	if f.Spec.Distinct != "" {
		targetPath := s.Path
		if f.Spec.Name == UnroutedProbing {
			targetPath = strings.ToLower(targetPath)
		}
		digest := sha256.Sum256([]byte(targetPath))
		meta["http_path"] = hex.EncodeToString(digest[:])
	}
	return &pipeline.Event{
		Type:          pipeline.LOG,
		ExpectMode:    pipeline.TIMEMACHINE,
		Process:       true,
		Time:          at,
		MarshaledTime: at.Format(time.RFC3339Nano),
		Meta:          meta,
		Parsed:        map[string]string{"static_ressource": strconv.FormatBool(StaticResource(s.Path))},
	}, true
}

// add evaluates all loaded scenarios against s in deterministic order using
// isolated Event objects so concurrent bucket goroutines never share mutable maps.
func (e *engine) add(ctx context.Context, s logstore.RequestSignal) bool {
	at := time.UnixMicro(s.StartedAtUnixUs).UTC()
	for _, name := range e.order {
		f := e.factories[name]
		evt, ok := newEvent(s, at, f)
		if !ok {
			continue
		}
		env := map[string]any{"evt": evt}
		allowed, err := expr.Run(f.RunTimeFilter, env)
		if err != nil {
			return false
		}
		if allowed == false {
			continue
		}
		if allowed != true {
			return false
		}
		groupRaw, err := expr.Run(f.RunTimeGroupBy, env)
		if err != nil {
			return false
		}
		group, ok := groupRaw.(string)
		if !ok || group == "" {
			return false
		}
		key := f.BucketKey(strconv.FormatUint(s.SiteRouteID, 10) + "/" + group)
		if !e.pour(ctx, key, at, s, f, evt) {
			return false
		}
	}
	return true
}

func (e *engine) pour(ctx context.Context, key string, at time.Time, s logstore.RequestSignal, f *leakybucket.BucketFactory, evt *pipeline.Event) bool {
	for ctx.Err() == nil {
		if prior, ok := e.active[key]; ok && !at.Before(prior.expires) {
			e.release(key)
		}
		_, active := e.active[key]
		if len(e.active) > 0 && (e.pending >= maxPending || !active && len(e.active) >= maxBuckets) {
			oldest := e.earliest()
			if e.evicted != nil && at.Before(e.active[oldest].expires) {
				e.evicted()
			}
			e.release(oldest)
		}
		bucket, err := e.bucket(ctx, key, f)
		if err != nil {
			return false
		}
		scope, ok := e.active[key]
		if !ok {
			scope = bucketScope{
				route:    s.SiteRouteID,
				host:     s.Host,
				ip:       s.IP,
				scenario: f.Spec.Name,
				version:  f.Spec.ScenarioVersion,
			}
			e.active[key] = scope
		}
		select {
		case bucket.In <- evt:
			scope.inputs++
			scope.expires = at.Add(bucket.Duration)
			e.active[key] = scope
			e.pending++
			return true
		case result := <-e.results:
			e.finish(result)
		case <-ctx.Done():
			return false
		}
	}
	return false
}

func (e *engine) bucket(ctx context.Context, key string, factory *leakybucket.BucketFactory) (*leakybucket.Leaky, error) {
	if bucket, ok := e.store.Load(key); ok {
		return bucket, nil
	}
	bucketInit.Lock()
	defer bucketInit.Unlock()
	return leakybucket.LoadOrStoreBucketFromHolder(ctx, key, e.store, factory, pipeline.TIMEMACHINE)
}

func (e *engine) earliest() string {
	var key string
	var expires time.Time
	for k, scope := range e.active {
		if key == "" || scope.expires.Before(expires) || scope.expires.Equal(expires) && k < key {
			key, expires = k, scope.expires
		}
	}
	return key
}

func (e *engine) allowEmit(key, scenario string, end time.Time) bool {
	interval := e.cooldowns[scenario]
	if interval <= 0 {
		return true
	}
	if until, ok := e.muted.Get(key); ok && end.Before(until) {
		return false
	}
	e.muted.Add(key, end.Add(interval))
	return true
}

func (e *engine) finish(result pipeline.Event) {
	key := result.Overflow.Mapkey
	scope, ok := e.active[key]
	if !ok {
		return
	}
	delete(e.active, key)
	e.store.Delete(key)
	e.pending -= scope.inputs
	if evidence, ok := normalize(result, scope); ok && e.allowEmit(key, scope.scenario, evidence.EndedAt) {
		e.emit(evidence)
	}
}

// A bucket emits exactly one terminal result (including cancellation and
// underflow). Drain pending results while cancelling so already-overflowed
// buckets never block on an unbuffered Suicide send.
func (e *engine) release(key string) {
	for {
		b, ok := e.store.Load(key)
		if !ok {
			return
		}
		select {
		case b.Suicide <- true:
			for {
				result := <-e.results
				e.finish(result)
				if result.Overflow.Mapkey == key {
					return
				}
			}
		case result := <-e.results:
			e.finish(result)
		}
	}
}

func (e *engine) close() {
	for len(e.active) > 0 {
		for key := range e.active {
			e.release(key)
			break
		}
	}
}
