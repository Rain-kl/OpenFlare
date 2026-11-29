package agent

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/performance"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"gorm.io/gorm"
)

const (
	ofcNeighborsKey = "ofc-neighbors.v1"
	ofcPeerLifetime = 30 * time.Second
)

func ofcEligible(node *model.OpenFlareNode) bool {
	return node.NodeType == nodeTypeEdge && node.Engine == enginePingora &&
		node.NetworkGroup != "" && node.IPManualOverride && isPublicNodeIP(node.IP) && !node.IsQuarantined()
}

func applyOFCPeer(ctx context.Context, node *model.OpenFlareNode, report *protocol.OFCPeerAdvertisement) {
	node.OFCPeerPort, node.OFCPeerCertificate = 0, ""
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
	}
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
	peers, err := repository.ListOpenFlareOFCNeighbors(ctx, node, time.Now().Add(-ofcPeerLifetime))
	if err != nil {
		return nil, err
	}
	neighbors := make([]protocol.OFCNeighbor, 0, len(peers))
	for _, peer := range peers {
		if !isPublicNodeIP(peer.IP) {
			continue
		}
		neighbors = append(neighbors, protocol.OFCNeighbor{
			NodeID:      peer.NodeID,
			Address:     net.JoinHostPort(peer.IP, strconv.Itoa(int(peer.OFCPeerPort))),
			Certificate: peer.OFCPeerCertificate,
		})
	}
	resource, err := inlineResource(neighbors, "")
	return map[string]configResource{ofcNeighborsKey: resource}, err
}
