package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/stretchr/testify/require"
)

func TestOFCHeartbeatDirectory(t *testing.T) {
	t.Cleanup(setupAgentAuthTestDB(t))
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&model.OpenFlarePerformancePolicy{}))
	defaultKey := model.DefaultPerformancePolicyKey
	require.NoError(t, repository.CreatePerformancePolicy(ctx, &model.OpenFlarePerformancePolicy{
		Name: "OFC", PresetKey: &defaultKey, SettingsJSON: `{"ofc_peer_port":9443}`,
	}))
	now := time.Now()
	makeNode := func(id string) model.OpenFlareNode {
		return model.OpenFlareNode{
			NodeID: id, AccessToken: "test-" + id, IP: "8.8.8.8", IPManualOverride: true,
			Engine: enginePingora, NodeType: nodeTypeEdge, NetworkGroup: "test-group", LastSeenAt: &now,
		}
	}
	ad := func(id string, port uint16) *protocol.OFCPeerAdvertisement {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		certificate := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{"ofc.openflare.internal"}, BasicConstraintsValid: true,
			NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, pub, key)
		require.NoError(t, err)
		return &protocol.OFCPeerAdvertisement{Port: port, Certificate: base64.StdEncoding.EncodeToString(der)}
	}
	publish := func(node model.OpenFlareNode, report *protocol.OFCPeerAdvertisement) *model.OpenFlareNode {
		require.NoError(t, repository.CreateOpenFlareNode(ctx, &node))
		previous := node
		applyOFCPeer(ctx, &node, report)
		require.NoError(t, persistNodeRuntime(ctx, &previous, &node))
		stored, err := repository.GetOpenFlareNodeByNodeID(ctx, node.NodeID)
		require.NoError(t, err)
		return stored
	}

	target := publish(makeNode("n50"), ad("n50", 9443))
	require.EqualValues(t, 9443, target.OFCPeerPort)
	for _, id := range []string{"n10", "n20", "n30", "n60", "n70", "n80"} {
		require.EqualValues(t, 9443, publish(makeNode(id), ad(id, 9443)).OFCPeerPort)
	}
	require.Zero(t, publish(makeNode("n41"), ad("n42", 9443)).OFCPeerPort)
	require.Zero(t, publish(makeNode("n42"), ad("n42", 9444)).OFCPeerPort)
	for _, role := range []string{"relay", "connector"} {
		node := makeNode(role)
		node.NodeType = role
		require.Zero(t, publish(node, ad(role, 9443)).OFCPeerPort)
	}
	stale := makeNode("n71")
	then := now.Add(-time.Minute)
	stale.LastSeenAt = &then
	publish(stale, ad("n71", 9443))
	quarantined := makeNode("n51")
	quarantined.QuarantinedAt = &now
	require.Zero(t, publish(quarantined, ad("n51", 9443)).OFCPeerPort)

	resources, err := describeOFCNeighbors(ctx, target)
	require.NoError(t, err)
	var neighbors []protocol.OFCNeighbor
	require.NoError(t, json.Unmarshal([]byte(resources[ofcNeighborsKey].InlineJSON), &neighbors))
	var ids []string
	for _, neighbor := range neighbors {
		ids = append(ids, neighbor.NodeID)
	}
	require.Equal(t, []string{"n30", "n20", "n60", "n70"}, ids)
}
