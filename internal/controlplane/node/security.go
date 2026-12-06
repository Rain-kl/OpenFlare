// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
)

const maxQuarantineReasonRunes = 255

// CredentialMatch identifies the credential being replaced by a management action.
type CredentialMatch struct {
	ID          uint
	NodeID      string
	AccessToken string
}

// SecurityState is the persisted identity state after a credential rotation.
type SecurityState struct {
	AccessToken   string
	Status        string
	QuarantinedAt *time.Time
	Reason        string
	UpdatedAt     time.Time
}

// Quarantine isolates the node and revokes its previous credential.
func Quarantine(ctx context.Context, match CredentialMatch, reason string) (SecurityState, error) {
	now := time.Now().UTC()
	runes := []rune(strings.TrimSpace(reason))
	if len(runes) > maxQuarantineReasonRunes {
		runes = runes[:maxQuarantineReasonRunes]
	}
	return changeSecurity(ctx, match, SecurityState{Status: "quarantined", QuarantinedAt: &now, Reason: string(runes), UpdatedAt: now})
}

// Reinstate clears quarantine and resets stale heartbeat facts for the rebuilt node.
func Reinstate(ctx context.Context, match CredentialMatch) (SecurityState, error) {
	return changeSecurity(ctx, match, SecurityState{Status: "pending", UpdatedAt: time.Now().UTC()})
}

func changeSecurity(ctx context.Context, match CredentialMatch, state SecurityState) (SecurityState, error) {
	token, err := NewAccessToken()
	if err != nil {
		return SecurityState{}, err
	}
	state.AccessToken = token
	changes := map[string]any{
		"access_token": token, "status": state.Status, "quarantined_at": state.QuarantinedAt,
		"quarantine_reason": state.Reason, "updated_at": state.UpdatedAt,
	}
	if state.QuarantinedAt == nil {
		changes["last_seen_at"] = nil
		changes["compute_capacity_json"] = ""
		changes["compute_capacity_at"] = nil
	}
	if err := store.ChangeSecurity(ctx, match.ID, match.NodeID, match.AccessToken, changes); err != nil {
		return SecurityState{}, err
	}
	listener.EmitNodeTokenRevoked(ctx, listener.NodeTokenRevoked{
		NodeID: match.NodeID, OldToken: match.AccessToken, Reason: state.Reason,
	})
	return state, nil
}
