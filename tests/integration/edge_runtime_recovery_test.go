// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ofnode "github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

// TestNativeEdgeRecovery exercises a real Rust Edge process against the
// production API handlers and migrated SQL datastore. The loopback transport
// can be disconnected without replacing any enrollment or configuration API.
func TestNativeEdgeRecovery(t *testing.T) {
	binary := os.Getenv("OPENFLARE_TEST_EDGE_BIN")
	if binary == "" {
		t.Skip("set OPENFLARE_TEST_EDGE_BIN to a locally runnable Edge executable")
	}
	require.True(t, filepath.IsAbs(binary), "Edge executable must be an absolute path")
	engine, seed, cleanup := setupCoreChainTest(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	const host = "native-edge.example.com"
	const originBody = "native-edge-origin"

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, originBody)
	}))
	t.Cleanup(origin.Close)
	originHost, originPort, err := net.SplitHostPort(origin.Listener.Addr().String())
	require.NoError(t, err)
	admin := adminAuthHeaders(seed.Token)
	originReply := performJSONRequest(t, engine, http.MethodPost, apiPath("/origins/"), map[string]any{
		"name": "native edge fixture", "address": originHost,
	}, admin)
	require.Equal(t, http.StatusOK, originReply.Code, originReply.Body.String())
	originID := uint(unmarshalAPIMap(t, requireAPIOK(t, originReply).Data)["id"].(float64))

	certPEM, keyPEM := generateIntegrationTestCert(t, host)
	certReply := performJSONRequest(t, engine, http.MethodPost, apiPath("/tls-certificates/"), map[string]any{
		"name": "native edge fixture", "cert_pem": certPEM, "key_pem": keyPEM,
	}, admin)
	require.Equal(t, http.StatusOK, certReply.Code, certReply.Body.String())
	certID := uint(unmarshalAPIMap(t, requireAPIOK(t, certReply).Data)["id"].(float64))
	zone := fixtures.Zone{Domain: "example.com"}
	require.NoError(t, db.DB(ctx).Create(&zone).Error)
	domain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: host, CertID: &certID}
	require.NoError(t, db.DB(ctx).Create(&domain).Error)
	routeReply := performJSONRequest(t, engine, http.MethodPost, apiPath("/proxy-routes/"), map[string]any{
		"site_name": "native-edge", "zone_domain_ids": []uint{domain.ID},
		"origin_id": originID, "origin_scheme": "http", "origin_port": originPort,
		"enabled": true, "enable_https": true,
	}, admin)
	require.Equal(t, http.StatusOK, routeReply.Code, routeReply.Body.String())
	require.NoError(t, publication.RefreshSiteSnapshot(ctx))
	active, err := publication.ActiveSiteRelease(ctx, "pingora")
	require.NoError(t, err)
	require.Contains(t, active.SnapshotJSON, host)
	bootstrap, err := ofnode.GetBootstrapToken(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, bootstrap.DiscoveryToken)

	var offline atomic.Bool
	var upgrades atomic.Int32
	var connectionsMu sync.Mutex
	connections := make(map[net.Conn]struct{})
	control := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "fixture control plane unavailable", http.StatusServiceUnavailable)
			return
		}
		engine.ServeHTTP(w, r)
	}))
	control.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		connectionsMu.Lock()
		defer connectionsMu.Unlock()
		switch state {
		case http.StateNew:
			connections[conn] = struct{}{}
		case http.StateHijacked:
			upgrades.Add(1)
		case http.StateClosed:
			delete(connections, conn)
		}
	}
	caPEM, serverCertificate := nativeControlCertificate(t)
	control.TLS = &tls.Config{Certificates: []tls.Certificate{serverCertificate}, MinVersion: tls.VersionTLS12}
	control.StartTLS()
	closeConnections := func() {
		connectionsMu.Lock()
		defer connectionsMu.Unlock()
		for conn := range connections {
			_ = conn.Close()
			delete(connections, conn)
		}
	}
	t.Cleanup(func() {
		closeConnections()
		control.Close()
	})

	stateDir := t.TempDir()
	tokenFile := filepath.Join(stateDir, "bootstrap-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(bootstrap.DiscoveryToken), 0o600))
	caFile := filepath.Join(stateDir, "fixture-ca.pem")
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))
	httpAddr, tlsAddr := nativeFixtureAddress(t), nativeFixtureAddress(t)
	for httpAddr == tlsAddr {
		tlsAddr = nativeFixtureAddress(t)
	}

	logPath := filepath.Join(stateDir, "edge.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })
	var edge *exec.Cmd
	stopEdge := func() {
		if edge != nil {
			_ = edge.Process.Kill()
			_ = edge.Wait()
			edge = nil
		}
	}
	t.Cleanup(func() {
		stopEdge()
		if t.Failed() {
			data, _ := os.ReadFile(logPath)
			if len(data) > 16000 {
				data = data[len(data)-16000:]
			}
			t.Logf("Edge log tail:\n%s", data)
		}
	})
	startEdge := func() {
		t.Helper()
		cmd := exec.Command(binary, "run", "--server-url", control.URL,
			"--token-file", tokenFile, "--state-dir", stateDir,
			"--http-listen", httpAddr, "--tls-listen", tlsAddr, "--ofc-peer-port", "0") //nolint:gosec // opt-in fixture executable and loopback endpoints
		// Block external IP-discovery requests through the proxy environment;
		// loopback controller and origin requests bypass that proxy.
		cmd.Env = append(os.Environ(),
			"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
			"ALL_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost",
			"http_proxy=http://127.0.0.1:1", "https_proxy=http://127.0.0.1:1",
			"all_proxy=http://127.0.0.1:1", "no_proxy=127.0.0.1,localhost",
			"SSL_CERT_FILE="+caFile, "RUST_LOG=info")
		cmd.Stdout, cmd.Stderr = log, log
		require.NoError(t, cmd.Start())
		edge = cmd
	}

	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM([]byte(certPEM)))
	transport := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12},
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	t.Cleanup(transport.CloseIdleConnections)
	proxiesOrigin := func(scheme, address string) bool {
		req, err := http.NewRequest(http.MethodGet, scheme+"://"+address+"/", nil)
		if err != nil {
			return false
		}
		req.Host = host
		response, err := client.Do(req)
		if err != nil {
			return false
		}
		defer response.Body.Close()
		data, err := io.ReadAll(io.LimitReader(response.Body, 4096))
		return err == nil && response.StatusCode == http.StatusOK && string(data) == originBody
	}
	// Some route policies redirect HTTP to HTTPS. Accept only the expected
	// same-host redirect or actual origin response as evidence of HTTP service.
	httpAvailable := func() bool {
		req, err := http.NewRequest(http.MethodGet, "http://"+httpAddr+"/", nil)
		if err != nil {
			return false
		}
		req.Host = host
		response, err := client.Do(req)
		if err != nil {
			return false
		}
		defer response.Body.Close()
		if response.StatusCode == http.StatusMovedPermanently || response.StatusCode == http.StatusPermanentRedirect {
			return response.Header.Get("Location") == "https://"+host+"/"
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 4096))
		return err == nil && response.StatusCode == http.StatusOK && string(data) == originBody
	}

	startEdge()
	require.Eventually(t, func() bool { return proxiesOrigin("https", tlsAddr) && upgrades.Load() > 0 },
		45*time.Second, 200*time.Millisecond, "Discovery, HTTPS origin and real WSS handshake")
	require.True(t, httpAvailable())
	identityPath := filepath.Join(stateDir, "identity.json")
	identity, err := os.ReadFile(identityPath)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(identity, &fields))
	require.NotEmpty(t, fields["node_id"])
	require.NotEmpty(t, fields["agent_token"])
	snapshot, err := os.ReadFile(filepath.Join(stateDir, "snapshot.json"))
	require.NoError(t, err)
	require.NotContains(t, string(snapshot), "PRIVATE KEY")
	require.NotContains(t, string(snapshot), "key_pem")
	t.Log("PASS real Discovery, WSS, HTTPS reverse proxy and memory-only TLS")

	offline.Store(true)
	closeConnections()
	require.True(t, proxiesOrigin("https", tlsAddr), "running Edge must serve HTTPS without control plane")
	stopEdge()
	startEdge()
	require.Eventually(t, httpAvailable, 30*time.Second, 200*time.Millisecond,
		"cold-start HTTP from saved snapshot")
	require.False(t, proxiesOrigin("https", tlsAddr), "cold-start HTTPS needs keys from control plane")
	recoveredIdentity, err := os.ReadFile(identityPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(identity, recoveredIdentity), "restart must retain enrolled identity")
	t.Log("PASS offline cold start restores HTTP without persisting TLS keys")

	before := upgrades.Load()
	offline.Store(false)
	require.Eventually(t, func() bool { return proxiesOrigin("https", tlsAddr) && upgrades.Load() > before },
		45*time.Second, 200*time.Millisecond, "HTTPS key hydration and WSS reconnect")
	nodeReply := performJSONRequest(t, engine, http.MethodGet, apiPath("/nodes/"), nil, admin)
	require.Equal(t, http.StatusOK, nodeReply.Code)
	nodes := unmarshalAPISlice(t, requireAPIOK(t, nodeReply).Data)
	require.Len(t, nodes, 1, "offline restart must not duplicate node")
	t.Log("PASS actual Control Plane reconnect restores HTTPS and preserves node identity")
}

func nativeFixtureAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	return address
}

func nativeControlCertificate(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Native fixture CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: key}
}
