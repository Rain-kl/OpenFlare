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
}

type engine struct {
	factories map[string]*leakybucket.BucketFactory
	store     *leakybucket.BucketStore
	results   <-chan pipeline.Event
	active    map[string]bucketScope
	emit      func(Evidence)
}

// CrowdSec v1.8.3 uses a package-global rand.Rand for factory names and
// bucket UUIDs. Serialize only construction across live and replay workers.
var bucketInit sync.Mutex

// Upstream's loader takes filenames. Only the two embedded definitions are
// staged here, never traffic, remote rules or user-supplied expressions.
func loadEngine(emit func(Evidence)) (_ *engine, err error) {
	f, err := os.CreateTemp("", "openflare-scenarios-*.yaml")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	_, err = f.WriteString(scenarios)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	item := &cwhub.Item{State: cwhub.ItemState{LocalPath: f.Name(), LocalVersion: scenarioVersion}}
	bucketInit.Lock()
	holders, results, err := leakybucket.LoadBuckets(&csconfig.CrowdsecServiceCfg{}, &cwhub.Hub{}, []*cwhub.Item{item}, false)
	bucketInit.Unlock()
	if err != nil {
		return nil, err
	}
	e := &engine{store: leakybucket.NewBucketStore(), results: results, active: make(map[string]bucketScope), factories: make(map[string]*leakybucket.BucketFactory), emit: emit}
	for i := range holders {
		e.factories[holders[i].Spec.Name] = &holders[i]
	}
	if e.factories[attackSeries] == nil || e.factories[rateSeries] == nil {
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
	factory := e.factories[scenario]
	key := factory.BucketKey(strconv.FormatUint(s.SiteRouteID, 10) + "/" + s.Host + "/" + s.IP.String())
	at := time.UnixMicro(s.StartedAtUnixUs).UTC()
	evt := &pipeline.Event{Type: pipeline.LOG, ExpectMode: pipeline.TIMEMACHINE, Process: true, Time: at, MarshaledTime: at.Format(time.RFC3339Nano), Meta: map[string]string{"source_ip": s.IP.String(), "request_id": s.RequestID, "node_id": s.NodeID}}
	for ctx.Err() == nil {
		if prior, ok := e.active[key]; ok && !at.Before(prior.expires) {
			e.release(key)
		}
		if _, ok := e.active[key]; !ok && len(e.active) >= maxBuckets {
			// Discard the earliest expiring scope instead of stopping all
			// detectors when many distinct sources arrive in a burst.
			e.release(e.earliest())
		}
		bucket, err := e.bucket(ctx, key, factory)
		if err != nil {
			return false
		}
		e.active[key] = bucketScope{route: s.SiteRouteID, host: s.Host, ip: s.IP, scenario: scenario, expires: at.Add(bucket.Duration)}
		select {
		case bucket.In <- evt:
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
	if evidence, ok := normalize(result, scope); ok {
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
