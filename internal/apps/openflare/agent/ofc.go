// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/performance"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"gorm.io/gorm"
)

const (
	ofcNeighborsKey  = "ofc-neighbors.v1"
	ofcFillOwnersKey = "ofc-fill-owners.v1"
	maxOFCFillOwners = 16
	ofcPeerLifetime  = 30 * time.Second
	maxOFCLinks      = 4
	maxOFCProbes     = 1
	maxOFCBackbone   = 1
	maxOFCReports    = maxOFCLinks + maxOFCProbes + maxOFCBackbone
	maxOFCRTTMicros  = 10 * 1_000_000
	ofcLinkIDBytes   = 16
)

func ofcEligible(node *model.OpenFlareNode) bool {
	return node.NodeType == nodeTypeEdge && node.Engine == enginePingora &&
		node.NetworkGroup != "" && node.IPManualOverride && isPublicNodeIP(node.IP) && !node.IsQuarantined()
}

func applyOFCPeer(ctx context.Context, node *model.OpenFlareNode, report *protocol.OFCPeerAdvertisement) {
	node.OFCPeerPort, node.OFCPeerCertificate = 0, ""
	node.OFCPeerLinksJSON = ""
	node.OFCPeerLinksAt = nil
	if report == nil || report.Port == 0 || !ofcEligible(node) {
		return
	}
	encoded, err := repository.GetNodePerformancePolicy(ctx, node.NodeID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "resolve OFC policy for node %s: %v", node.NodeID, err)
		}
		return
	}
	settings, err := performance.Decode(encoded)
	if err != nil {
		logger.WarnF(ctx, "decode OFC policy for node %s: %v", node.NodeID, err)
		return
	}
	if port, ok := settings[performance.OFCPeerPortKey].(int); !ok || port != int(report.Port) {
		return
	}
	if validateOFCCertificate(node.NodeID, report.Certificate, time.Now()) {
		node.OFCPeerPort, node.OFCPeerCertificate = report.Port, report.Certificate
		node.OFCPeerLinksJSON = encodeOFCLinkObservations(ctx, node.NodeID, report)
		if node.OFCPeerLinksJSON != "" {
			receivedAt := time.Now().UTC()
			node.OFCPeerLinksAt = &receivedAt
		}
	}
}

func encodeOFCLinkObservations(ctx context.Context, nodeID string, report *protocol.OFCPeerAdvertisement) string {
	links := report.Links
	if len(links) == 0 || len(links) > maxOFCReports {
		return ""
	}
	seen := make(map[string]struct{}, len(links))
	accepted := make([]protocol.OFCLinkObservation, 0, len(links))
	extra, backbone := 0, 0
	for _, link := range links {
		if !allowedOFCObservation(nodeID, link, report) {
			continue
		}
		if _, duplicate := seen[link.NodeID]; duplicate {
			return ""
		}
		seen[link.NodeID] = struct{}{}
		if link.Probe || link.Staging {
			extra++
		}
		if link.Backbone {
			backbone++
		}
		accepted = append(accepted, link)
	}
	if len(accepted) == 0 || extra > maxOFCProbes || backbone > maxOFCBackbone || len(accepted)-extra-backbone > maxOFCLinks {
		return ""
	}
	encoded, err := json.Marshal(accepted)
	if err != nil {
		logger.ErrorF(ctx, "encode OFC link observations for node %s: %v", nodeID, err)
		return ""
	}
	return string(encoded)
}

func allowedOFCObservation(nodeID string, link protocol.OFCLinkObservation, report *protocol.OFCPeerAdvertisement) bool {
	if link.Backbone {
		return report.BackboneSupported && !link.Probe && !link.Staging && validOFCLinkObservation(nodeID, link)
	}
	return (!link.Probe || report.ProbeSupported && !link.Staging) &&
		(!link.Staging || report.TopologySupported) && validOFCLinkObservation(nodeID, link)
}

func validOFCLinkObservation(nodeID string, link protocol.OFCLinkObservation) bool {
	if link.NodeID == "" || link.NodeID == nodeID || len(link.NodeID) > 64 || len(link.ConnectionID) != hex.EncodedLen(ofcLinkIDBytes) ||
		link.RTTMicros == 0 || link.RTTMicros > maxOFCRTTMicros || link.LostPackets > link.SentPackets {
		return false
	}
	var decoded [ofcLinkIDBytes]byte
	_, err := hex.Decode(decoded[:], []byte(link.ConnectionID))
	return err == nil
}

func validateOFCCertificate(nodeID, encoded string, now time.Time) bool {
	if len(encoded) == 0 || len(encoded) > 1024 {
		return false
	}
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil || certificate.Subject.CommonName != nodeID || certificate.IsCA ||
		!certificate.BasicConstraintsValid || certificate.PublicKeyAlgorithm != x509.Ed25519 ||
		certificate.KeyUsage != x509.KeyUsageDigitalSignature ||
		now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
		return false
	}
	return certificate.VerifyHostname("ofc.openflare.internal") == nil &&
		certificate.CheckSignature(certificate.SignatureAlgorithm, certificate.RawTBSCertificate, certificate.Signature) == nil
}

func describeOFCNeighbors(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	neighbors, err := listOFCNeighbors(ctx, node, time.Now().Add(-ofcPeerLifetime))
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(neighbors, "")
	return map[string]configResource{ofcNeighborsKey: resource}, err
}

func listOFCNeighbors(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]protocol.OFCNeighbor, error) {
	peers, err := repository.ListOpenFlareOFCNeighbors(ctx, node, since)
	if err != nil {
		return nil, err
	}
	neighbors := make([]protocol.OFCNeighbor, 0, len(peers))
	for _, peer := range peers {
		if !isPublicNodeIP(peer.IP) {
			continue
		}
		neighbors = append(neighbors, ofcNeighbor(peer))
	}
	return neighbors, nil
}

func ofcNeighbor(peer model.OpenFlareNode) protocol.OFCNeighbor {
	return protocol.OFCNeighbor{
		NodeID:      peer.NodeID,
		Address:     net.JoinHostPort(peer.IP, strconv.Itoa(int(peer.OFCPeerPort))),
		Certificate: peer.OFCPeerCertificate,
	}
}

func describeOFCFillOwners(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	groups := config.Config.OFCFillGroups
	index := slices.IndexFunc(groups, func(group config.OFCFillGroupConfig) bool {
		return group.NetworkGroup == node.NetworkGroup
	})
	if index < 0 || len(groups[index].Owners) == 0 {
		return nil, nil
	}
	configured := groups[index].Owners
	if len(configured) > maxOFCFillOwners {
		return nil, errors.New("too many OFC fill owners")
	}
	candidates, err := repository.ListOpenFlareOFCFillCandidates(ctx, node.NetworkGroup, configured, time.Now().Add(-ofcPeerLifetime))
	if err != nil {
		return nil, err
	}
	owners := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if isPublicNodeIP(candidate.IP) {
			owners = append(owners, candidate.NodeID)
		}
	}
	if len(owners) == 0 {
		return nil, nil
	}
	slices.Sort(owners)
	resource, err := inlineResource(owners, "")
	return map[string]configResource{ofcFillOwnersKey: resource}, err
}
