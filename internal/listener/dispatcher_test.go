// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package listener

import (
	"context"
	"sync"
	"testing"

	"github.com/Rain-kl/Wavelet/internal/model"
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
