// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	qtypeA    = "A"
	qtypeAAAA = "AAAA"
)

// SimulateInput requests an offline/debug SmartDNS routing simulation on a connected openflare-dns instance.
type SimulateInput struct {
	AtUnix   *uint64 `json:"at_unix,omitempty"`
	Domain   string  `json:"domain"`
	QType    string  `json:"qtype"` // A, AAAA or CNAME
	ClientIP string  `json:"client_ip"`
	PolicyID *uint   `json:"policy_id,omitempty"`
	HasECS   *bool   `json:"has_ecs,omitempty"`
}

// SimulatorClientContext exposes resolved client Geo/ASN metadata reported by openflare-dns.
type SimulatorClientContext = protocol.DNSSimulateClient

// SimulateResult combines client context and 4-stage SmartDNS selection trace returned by openflare-dns.
type SimulateResult = protocol.DNSSimulateResult

// SimulateResolution validates input and delegates simulation to an online openflare-dns instance over WebSocket.
func SimulateResolution(ctx context.Context, input SimulateInput) (*SimulateResult, error) {
	domain := cpdns.NormalizeDomain(input.Domain)
	if domain == "" {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorDomainInvalid)
	}
	if net.ParseIP(strings.TrimSpace(input.ClientIP)) == nil {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorIPInvalid)
	}
	qtype := strings.ToUpper(strings.TrimSpace(input.QType))
	if qtype == "" {
		qtype = qtypeA
	}
	if qtype != qtypeA && qtype != qtypeAAAA && qtype != "CNAME" {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorQTypeInvalid)
	}

	req := protocol.DNSSimulateRequestPayload{
		AtUnix:   input.AtUnix,
		Domain:   domain,
		QType:    qtype,
		ClientIP: strings.TrimSpace(input.ClientIP),
		PolicyID: input.PolicyID,
		HasECS:   input.HasECS,
	}
	if input.PolicyID != nil && *input.PolicyID > 0 {
		policy, err := cpdns.GetStoredSnapshotPolicy(ctx, *input.PolicyID)
		if err != nil {
			return nil, err
		}
		req.Policy = &policy
	}

	requiresAlias, err := simulationRequiresAlias(ctx, req)
	if err != nil {
		return nil, err
	}
	resp, err := websocket.SimulateDNS(ctx, req, requiresAlias)
	if err != nil {
		if requiresAlias && errors.Is(err, websocket.ErrNoDNSInstanceConnected) {
			return nil, newLogicError(http.StatusServiceUnavailable, cpdns.AliasUpgradeMessage)
		}
		if errors.Is(err, websocket.ErrNoDNSInstanceConnected) ||
			errors.Is(err, websocket.ErrDNSSimulateTimeout) ||
			errors.Is(err, websocket.ErrDNSSimulateDisconnected) {
			return nil, newLogicError(http.StatusServiceUnavailable, err.Error())
		}
		return nil, err
	}
	if resp.Error != "" {
		status := resp.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		return nil, newLogicError(status, resp.Error)
	}
	if resp.Result == nil {
		return nil, newLogicError(http.StatusBadGateway, errSimulatorEmptyResponse)
	}
	return resp.Result, nil
}

func simulationRequiresAlias(ctx context.Context, req protocol.DNSSimulateRequestPayload) (bool, error) {
	if req.QType == "CNAME" || req.AtUnix != nil {
		return true, nil
	}
	if req.Policy != nil {
		return len(cpdns.AliasTargets(req.Policy.JDMJSON)) > 0, nil
	}
	bundle, err := defaultSnapshotManager.EnsureCurrent(ctx)
	if err != nil {
		return false, err
	}
	return bundle.RequiresCNAME, nil
}
