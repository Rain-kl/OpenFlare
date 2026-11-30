// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package listener

import (
	"context"
	"slices"
	"sync"
)

type eventDispatcher[T any] struct {
	mu       sync.RWMutex
	handlers []func(context.Context, T)
}

func (d *eventDispatcher[T]) subscribe(handler func(context.Context, T)) {
	if handler == nil {
		return
	}
	d.mu.Lock()
	d.handlers = append(d.handlers, handler)
	d.mu.Unlock()
}

func (d *eventDispatcher[T]) emit(ctx context.Context, event T) {
	d.mu.RLock()
	snapshot := slices.Clone(d.handlers)
	d.mu.RUnlock()

	for _, handler := range snapshot {
		handler(ctx, event)
	}
}
