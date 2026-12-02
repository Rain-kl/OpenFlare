// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package listener

import (
	"context"
	"sync"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
)

func TestEventDispatcherIgnoresNilAndPreservesOrder(t *testing.T) {
	var d eventDispatcher[string]
	d.subscribe(nil)

	var seen []string
	d.subscribe(func(_ context.Context, event string) {
		seen = append(seen, "first:"+event)
	})
	d.subscribe(func(_ context.Context, event string) {
		seen = append(seen, "second:"+event)
	})

	d.emit(context.Background(), "ok")
	assert.Equal(t, []string{"first:ok", "second:ok"}, seen)
}

func TestEventDispatcherConcurrentSubscribeAndEmit(t *testing.T) {
	var d eventDispatcher[int]
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			d.subscribe(func(context.Context, int) {})
			d.emit(context.Background(), i)
		})
	}
	wg.Wait()
}

func TestNodeLifecycleEventsSkipEmptyIDs(t *testing.T) {
	nodeRegisteredDispatcher = eventDispatcher[NodeRegistered]{}
	nodeDeletedDispatcher = eventDispatcher[NodeDeleted]{}
	t.Cleanup(func() {
		nodeRegisteredDispatcher = eventDispatcher[NodeRegistered]{}
		nodeDeletedDispatcher = eventDispatcher[NodeDeleted]{}
	})

	var registered, deleted []string
	OnNodeRegistered(func(_ context.Context, event NodeRegistered) {
		registered = append(registered, event.NodeID)
	})
	OnNodeDeleted(func(_ context.Context, event NodeDeleted) {
		deleted = append(deleted, event.NodeID)
	})

	EmitNodeRegistered(context.Background(), "")
	EmitNodeDeleted(context.Background(), "")
	assert.Empty(t, registered)
	assert.Empty(t, deleted)

	EmitNodeRegistered(context.Background(), "edge-1")
	EmitNodeDeleted(context.Background(), "edge-1")
	assert.Equal(t, []string{"edge-1"}, registered)
	assert.Equal(t, []string{"edge-1"}, deleted)
}

func TestEmitAdminLoggedInFiltersNonAdminAndNilUser(t *testing.T) {
	adminLoggedInDispatcher = eventDispatcher[AdminLoggedIn]{}
	t.Cleanup(func() { adminLoggedInDispatcher = eventDispatcher[AdminLoggedIn]{} })

	var received []AdminLoggedIn
	OnAdminLoggedIn(nil)
	OnAdminLoggedIn(func(_ context.Context, event AdminLoggedIn) {
		received = append(received, event)
	})

	EmitAdminLoggedIn(context.Background(), nil, "1.1.1.1")
	EmitAdminLoggedIn(context.Background(), &model.User{ID: 1, IsAdmin: false}, "1.1.1.1")
	assert.Empty(t, received)

	admin := &model.User{ID: 2, IsAdmin: true}
	EmitAdminLoggedIn(context.Background(), admin, "203.0.113.10")
	assert.Len(t, received, 1)
	assert.Equal(t, admin, received[0].User)
	assert.Equal(t, "203.0.113.10", received[0].IP)
}
