// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	_ "embed"
	"errors"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/crowdsecurity/crowdsec/pkg/csconfig"
	"github.com/crowdsecurity/crowdsec/pkg/cwhub"
	"github.com/crowdsecurity/crowdsec/pkg/leakybucket"
	"github.com/crowdsecurity/crowdsec/pkg/pipeline"
)

const (
	attackSeries    = "openflare/repeated-attack-rule"
	rateSeries      = "openflare/repeated-429"
	scenarioVersion = "1.0"
)

//go:embed scenarios.yaml
var scenarios string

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
	probe     *probeWindow
	factories map[string]*leakybucket.BucketFactory
	store     *leakybucket.BucketStore
	results   <-chan pipeline.Event
	active    map[string]bucketScope
	emit      func(Evidence)
}

// CrowdSec v1.8.3 uses a package-global rand.Rand for factory names and
// bucket UUIDs. Serialize only construction across live and replay workers.
var bucketInit sync.Mutex

func loadEngine(emit func(Evidence)) (*engine, error) {
	return loadScenarios(scenarios, scenarioVersion, emit)
}

// Only embedded definitions go through the file loader. Web rules get
// independent bucket budgets, so a burst cannot displace WAF evidence.
func loadScenarios(body, version string, emit func(Evidence)) (_ *engine, err error) {
	f, err := os.CreateTemp("", "openflare-scenarios-*.yaml")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	_, err = f.WriteString(body)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	item := &cwhub.Item{State: cwhub.ItemState{LocalPath: f.Name(), LocalVersion: version}}
	bucketInit.Lock()
	defer bucketInit.Unlock()
	holders, results, err := leakybucket.LoadBuckets(&csconfig.CrowdsecServiceCfg{}, &cwhub.Hub{}, []*cwhub.Item{item}, false)
	if err != nil {
		return nil, err
	}
	e := &engine{store: leakybucket.NewBucketStore(), results: results, active: make(map[string]bucketScope), factories: make(map[string]*leakybucket.BucketFactory), emit: emit}
	for i := range holders {
		e.factories[holders[i].Spec.Name] = &holders[i]
	}
	if version == probeVersion {
		e.probe, err = newProbeWindow(e.factories[HTTPProbe])
		if err != nil {
			return nil, err
		}
	} else if e.factories[attackSeries] == nil || e.factories[rateSeries] == nil {
		return nil, errors.New("incomplete temporal scenario set")
	}
	return e, nil
}

// Use upstream's event-time buckets, with our typed selector and site-aware
// partition instead of running expressions supplied by administrators. One
// owner multiplexes the unbuffered inputs and the shared result stream.
func (e *engine) add(ctx context.Context, s logstore.RequestSignal) bool {
	scenario := rateSeries
	if s.AttackRule {
		scenario = attackSeries
	}
	at := time.UnixMicro(s.StartedAtUnixUs).UTC()
	evt := &pipeline.Event{Type: pipeline.LOG, ExpectMode: pipeline.TIMEMACHINE, Process: true, Time: at, MarshaledTime: at.Format(time.RFC3339Nano), Meta: map[string]string{"source_ip": s.IP.String(), "request_id": s.RequestID, "node_id": s.NodeID}}
	group := s.Host + "/" + s.IP.String()
	if e.probe != nil {
		scenario = HTTPProbe
		var err error
		group, err = probeGroup(e.factories[scenario], s, evt)
		if err != nil || group == "" {
			return err == nil
		}
	}
	factory := e.factories[scenario]
	key := factory.BucketKey(strconv.FormatUint(s.SiteRouteID, 10) + "/" + group)
	for ctx.Err() == nil {
		if prior, ok := e.active[key]; ok && !at.Before(prior.expires) {
			e.release(key)
		}
		// The upstream distinct cache lives as long as its bucket. Bound
		// even a continuous, slowly changing stream with no overflow.
		_, active := e.active[key]
		if e.probe != nil && e.probe.pending >= maxPending || !active && len(e.active) >= maxBuckets {
			oldest := e.earliest()
			if e.evicted != nil && at.Before(e.active[oldest].expires) {
				e.evicted()
			}
			e.release(oldest)
		}
		bucket, err := e.bucket(ctx, key, factory)
		if err != nil {
			return false
		}
		scope, ok := e.active[key]
		if !ok {
			scope = bucketScope{route: s.SiteRouteID, host: s.Host, ip: s.IP, scenario: scenario, version: factory.Spec.ScenarioVersion}
			e.active[key] = scope
		}
		select {
		case bucket.In <- evt:
			scope.inputs++
			scope.expires = at.Add(bucket.Duration)
			e.active[key] = scope
			if e.probe != nil {
				e.probe.pending++
			}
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

func (e *engine) finish(result pipeline.Event) {
	key := result.Overflow.Mapkey
	scope, ok := e.active[key]
	if !ok {
		return
	}
	delete(e.active, key)
	e.store.Delete(key)
	if e.probe != nil {
		e.probe.pending -= scope.inputs
	}
	if evidence, ok := normalize(result, scope); ok && (e.probe == nil || e.probe.accept(key, evidence.EndedAt)) {
		e.emit(evidence)
	}
}

// A bucket emits exactly one terminal result (including cancellation and
// underflow). Drain it before reusing its key, even during shutdown.
func (e *engine) release(key string) {
	if b, ok := e.store.Load(key); ok {
		b.Suicide <- true
		for {
			result := <-e.results
			e.finish(result)
			if result.Overflow.Mapkey == key {
				return
			}
		}
	}
}

func (e *engine) close() {
	for key := range e.active {
		e.release(key)
	}
}
