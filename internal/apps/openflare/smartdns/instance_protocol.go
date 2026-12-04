// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"context"

	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

// QuarantineInput contains an optional operator reason for isolating a SmartDNS instance.
type QuarantineInput struct {
	Reason string `json:"reason"`
}

// DiscoveryTokenView returns the SmartDNS standalone instance discovery token.
type DiscoveryTokenView struct {
	DiscoveryToken string `json:"discovery_token"`
}

// GetDiscoveryToken returns the global standalone DNS registration token.
func GetDiscoveryToken(ctx context.Context) (*DiscoveryTokenView, error) {
	tok, err := ensureSmartDNSDiscoveryToken(ctx)
	if err != nil {
		return nil, err
	}
	return &DiscoveryTokenView{DiscoveryToken: tok}, nil
}

// RotateDiscoveryToken rotates the global standalone DNS registration token.
func RotateDiscoveryToken(ctx context.Context) (*DiscoveryTokenView, error) {
	tok, err := cpdns.GenerateDiscoveryToken()
	if err != nil {
		return nil, err
	}
	if err := repository.SaveOrUpdateSystemConfig(ctx, model.ConfigKeySmartDNSDiscoveryToken, tok); err != nil {
		return nil, err
	}
	return &DiscoveryTokenView{DiscoveryToken: tok}, nil
}

// RecordDNSHeartbeat saves the heartbeat and reports the current published snapshot.
func RecordDNSHeartbeat(ctx context.Context, session *cpdns.InstanceSession, req protocol.DNSHeartbeatRequest) (*protocol.DNSHeartbeatResponse, error) {
	resp, err := cpdns.RecordDNSHeartbeat(ctx, session, req)
	if err != nil {
		return nil, err
	}
	if bundle := DefaultSnapshotManager().Current(); bundle != nil {
		resp.SnapshotVersion = bundle.Version()
		resp.SnapshotETag = bundle.ETag
	}
	return resp, nil
}
