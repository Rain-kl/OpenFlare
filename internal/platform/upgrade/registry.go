// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// StepFunc executes idempotent Go-level upgrade logic for a specific release version.
type StepFunc func(ctx context.Context) error

// Step defines a versioned upgrade hook executed once during startup reconciliation.
type Step struct {
	Version     string
	Description string
	Run         StepFunc
}

// Registry stores registered version upgrade steps keyed by normalized version.
type Registry struct {
	mu    sync.RWMutex
	steps map[string]Step
}

// NewRegistry returns an empty upgrade step registry.
func NewRegistry() *Registry {
	return &Registry{
		steps: make(map[string]Step),
	}
}

var defaultRegistry = NewRegistry()

// Register validates and stores an upgrade step in the registry.
func (r *Registry) Register(step Step) error {
	if step.Run == nil {
		return errors.New("upgrade step runner is required")
	}
	key, err := registryKey(step.Version)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.steps[key]; exists {
		return fmt.Errorf("duplicate upgrade step for version %s", step.Version)
	}
	r.steps[key] = step
	return nil
}

// Lookup returns the registered step matching version, if any.
func (r *Registry) Lookup(version string) (Step, bool) {
	key, err := registryKey(version)
	if err != nil {
		return Step{}, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	step, ok := r.steps[key]
	return step, ok
}

// RegisterStep registers a Go upgrade step on the default platform registry.
func RegisterStep(step Step) error {
	return defaultRegistry.Register(step)
}

// ResetRegistryForTest clears the default registry for isolated unit tests.
func ResetRegistryForTest() {
	defaultRegistry.mu.Lock()
	defer defaultRegistry.mu.Unlock()
	defaultRegistry.steps = make(map[string]Step)
}

func registryKey(raw string) (string, error) {
	if norm, ok := NormalizeSemver(raw); ok {
		return norm, nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") {
		return "", fmt.Errorf("invalid upgrade step version %q", raw)
	}
	return trimmed, nil
}
