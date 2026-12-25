// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns/internal/store"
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
