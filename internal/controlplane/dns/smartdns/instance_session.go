// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// InstanceSession holds the current state of an authenticated DNS instance.
type InstanceSession struct {
	instance *store.Instance
}

// InstanceID identifies the authenticated instance on the control channel.
func (s *InstanceSession) InstanceID() string {
	return s.instance.InstanceID
}

// IsQuarantined reports whether the authenticated instance is isolated.
func (s *InstanceSession) IsQuarantined() bool {
	return s.instance.IsQuarantined()
}

// AuthenticateInstance verifies the token and loads the state needed to process requests.
func AuthenticateInstance(ctx context.Context, token string) (*InstanceSession, error) {
	inst, err := store.GetDNSInstanceByAccessToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return &InstanceSession{instance: inst}, nil
}

// EmbeddedCredentials are supplied only to the local SmartDNS worker during startup.
type EmbeddedCredentials struct {
	InstanceID  string
	AccessToken string
}

// EnsureEmbeddedInstance registers the built-in DNS worker and returns its current token.
func EnsureEmbeddedInstance(ctx context.Context, name, listenAddr string) (EmbeddedCredentials, error) {
	token, err := generateHexToken(instanceTokenBytes)
	if err != nil {
		return EmbeddedCredentials{}, err
	}
	inst, err := store.EnsureEmbeddedDNSInstance(ctx, &store.Instance{
		InstanceID: embeddedInstanceID, Name: name, Mode: model.DNSInstanceModeEmbedded,
		ListenAddr: listenAddr, AccessToken: token, Version: "embedded", Status: model.DNSInstanceStatusPending,
	})
	if err != nil {
		return EmbeddedCredentials{}, err
	}
	return EmbeddedCredentials{InstanceID: inst.InstanceID, AccessToken: inst.AccessToken}, nil
}

// RecordEmbeddedStarted marks the built-in Go listener online after it binds.
func RecordEmbeddedStarted(ctx context.Context, listenAddr, version string) error {
	now := time.Now().UTC()
	return store.UpdateDNSInstanceRuntime(ctx, embeddedInstanceID, map[string]any{
		colInstanceStatus:    model.DNSInstanceStatusOnline,
		"version":            version,
		"listen_addr":        listenAddr,
		"last_seen_at":       &now,
		colInstanceLastError: "",
	})
}

// RecordEmbeddedFailure records a startup or subprocess failure.
func RecordEmbeddedFailure(ctx context.Context, failure error) error {
	return store.UpdateDNSInstanceRuntime(ctx, embeddedInstanceID, map[string]any{
		colInstanceStatus:    model.DNSInstanceStatusOffline,
		colInstanceLastError: failure.Error(),
	})
}

// RecordEmbeddedHeartbeat updates the built-in worker's heartbeat without public token authentication.
func RecordEmbeddedHeartbeat(ctx context.Context, req protocol.DNSHeartbeatRequest) error {
	inst, err := store.GetDNSInstanceByInstanceID(ctx, embeddedInstanceID)
	if err != nil {
		return err
	}
	_, err = recordDNSHeartbeat(ctx, inst, req)
	return err
}
