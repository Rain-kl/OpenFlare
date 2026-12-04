// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package pow manages site proof-of-work policies independently of WAF.
package pow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

// Policy is the administrator-facing site configuration.
type Policy struct {
	RouteID uint                 `json:"route_id"`
	Enabled bool                 `json:"enabled"`
	Config  edgeconfig.PoWConfig `json:"config"`
}

// ListPolicies lists configured policies; unconfigured sites use disabled defaults.
func ListPolicies(ctx context.Context) ([]Policy, error) {
	rows, err := cpsecurity.ListPoWPolicies(ctx)
	if err != nil {
		return nil, err
	}
	policies := make([]Policy, 0, len(rows))
	for _, row := range rows {
		var config edgeconfig.PoWConfig
		if err := json.Unmarshal([]byte(row.Config), &config); err != nil {
			return nil, err
		}
		policies = append(policies, Policy{RouteID: row.RouteID, Enabled: row.Enabled, Config: config})
	}
	return policies, nil
}

// GetPolicy returns a site's policy or its disabled defaults.
func GetPolicy(ctx context.Context, routeID uint) (*Policy, error) {
	if _, err := cpsite.GetProxyRouteByID(ctx, routeID); err != nil {
		return nil, err
	}
	row, err := cpsecurity.GetPoWPolicy(ctx, routeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &Policy{RouteID: routeID, Config: edgeconfig.DefaultPoWConfig()}, nil
	}
	if err != nil {
		return nil, err
	}
	var config edgeconfig.PoWConfig
	if err := json.Unmarshal([]byte(row.Config), &config); err != nil {
		return nil, err
	}
	return &Policy{RouteID: routeID, Enabled: row.Enabled, Config: config}, nil
}

// SavePolicy validates and replaces a site's independent PoW configuration.
func SavePolicy(ctx context.Context, routeID uint, input Policy) error {
	return SetPolicy(ctx, routeID, input.Enabled, &input.Config)
}

// SetPolicy preserves existing parameters when config is omitted.
func SetPolicy(ctx context.Context, routeID uint, enabled bool, config *edgeconfig.PoWConfig) error {
	value := edgeconfig.DefaultPoWConfig()
	if config != nil {
		value = *config
	}
	if err := edgeconfig.ValidatePoWConfig(value); err != nil {
		return &ValidationError{Err: err}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return cpsecurity.SetPoWPolicy(ctx, model.OpenFlarePoWPolicy{RouteID: routeID, Enabled: enabled, Config: string(raw)}, config == nil)
}

// ValidationError carries safe policy validation feedback.
type ValidationError struct{ Err error }

func (e *ValidationError) Error() string { return e.Err.Error() }

// CompileSitePolicies validates configured policies for the enabled snapshot routes.
func CompileSitePolicies(ctx context.Context, routeIDs []uint) (map[uint]Policy, error) {
	rows, err := cpsecurity.ListPoWPolicies(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[uint]model.OpenFlarePoWPolicy, len(rows))
	for _, row := range rows {
		byID[row.RouteID] = row
	}
	policies := make(map[uint]Policy)
	for _, id := range routeIDs {
		row, found := byID[id]
		if !found {
			continue
		}
		var config edgeconfig.PoWConfig
		if err := json.Unmarshal([]byte(row.Config), &config); err != nil {
			return nil, fmt.Errorf("invalid PoW policy for route %d: %w", id, err)
		}
		if err := edgeconfig.ValidatePoWConfig(config); err != nil {
			return nil, fmt.Errorf("invalid PoW policy for route %d: %w", id, err)
		}
		policies[id] = Policy{RouteID: id, Enabled: row.Enabled, Config: config}
	}
	return policies, nil
}
