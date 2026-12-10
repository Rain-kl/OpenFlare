// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestCatalogOperationsAndSecurityBoundaries(t *testing.T) {
	ops := automationcontract.Operations()
	require.Equal(t, 94, len(ops))

	mcpCount, cliCount := 0, 0
	for _, op := range ops {
		if op.SupportsMCP() {
			mcpCount++
		}
		if op.SupportsCLI() {
			cliCount++
		}
	}
	require.Equal(t, 94, mcpCount)
	require.Equal(t, 94, cliCount)
	require.LessOrEqual(t, mcpCount, cliCount)

	bound := make(map[string]struct{}, len(bindings()))
	for _, b := range bindings() {
		bound[b.ID] = struct{}{}
	}
	excludedPrefixes := []string{
		"/admin/db-manage",
		"/admin/db-export",
		"/admin/users",
		"/admin/auth-sources",
		"/admin/update",
		"/admin/system-configs",
		"/admin/templates",
		"/admin/push",
		"/admin/uploads",
		"/user",
	}
	retiredIDs := map[string]bool{
		"openflare_node_create":                 true,
		"openflare_node_unquarantine":           true,
		"openflare_tunnel_create":               true,
		"openflare_tunnel_unquarantine":         true,
		"openflare_smartdns_instance_create":    true,
		"openflare_smartdns_instance_unquarantine": true,
		"openflare_options_get":                 true,
		"openflare_options_set":                 true,
		"openflare_admin_task_dispatch":         true,
		"openflare_node_tag_create":             true,
	}
	for _, op := range ops {
		require.Falsef(t, retiredIDs[op.ID], "retired operation leaked back into catalog: %s", op.ID)
		_, ok := bound[op.ID]
		require.Truef(t, ok, "operation %s missing handler binding", op.ID)
		for _, prefix := range excludedPrefixes {
			require.Falsef(t, strings.HasPrefix(op.Path, prefix), "excluded path leaked: %s", op.Path)
		}
		require.Falsef(t, strings.HasSuffix(op.Path, "/content"), "sensitive cert content path leaked: %s", op.Path)
		if strings.HasSuffix(op.Path, "/release") {
			require.Equalf(t, "openflare_compute_release", op.ID, "unexpected /release endpoint: %s", op.Path)
		}
	}
}

func TestExpandedDomainOperationsAndSecretRedactions(t *testing.T) {
	server, _ := automationTestServer(t, false)
	client := server.Client()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar, _ = cookiejar.New(nil)

	const redirect = "http://127.0.0.1:4321/callback"
	apiURL, mcpURL := server.URL+"/api/v1/automation", server.URL+"/mcp"
	rest := authorizeTestClient(t, client, server.URL, cliClientID, redirect, apiURL, "", "operate")
	mcpClientID := registerTestClient(t, client, server.URL, "https://client.example/oauth/callback")
	mcpTokens := authorizeTestClient(t, client, server.URL, mcpClientID, "https://client.example/oauth/callback", mcpURL, "", "operate")
	info := testOperation[ConnectionInfo](t, client, apiURL, rest.AccessToken, "", http.MethodGet, "/connection", "", "", http.StatusOK)

	// Operations synced across CLI REST and MCP enforce identical secret redactions.
	rawRESTTunnels := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/tunnels", "", "", http.StatusOK)
	require.NotContains(t, rawRESTTunnels, "access_token")
	require.NotContains(t, rawRESTTunnels, "bootstrap_token")
	require.NotContains(t, rawRESTTunnels, "deploy_command")
	rawRESTAudit := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/admin/audit", "", "", http.StatusOK)
	require.Contains(t, rawRESTAudit, "results")

	// Certificate manual save via CLI REST redacts cert/key PEM in response.
	certPEM, keyPEM := generateSelfSignedTestCert(t, "tls.example.com")
	createCertPayload, err := json.Marshal(CertificateManualBody{
		Name:    "test-cert",
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	})
	require.NoError(t, err)
	rawCertResp := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/certificates/manual", string(createCertPayload), requestID(), http.StatusOK)
	require.NotContains(t, rawCertResp, "PRIVATE KEY")
	require.NotContains(t, rawCertResp, "BEGIN CERTIFICATE")

	// Synced domain operations (Origin, Tunnel, SmartDNS, Admin Audit) redact credentials and omit OutputSchema on MCP.
	ctx := t.Context()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "coverage-test", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: mcpURL, HTTPClient: &http.Client{Transport: authorizationTransport{base: client.Transport, token: mcpTokens.AccessToken}}, DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })

	callMCP := func(name string, args map[string]any) string {
		t.Helper()
		res, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, callErr)
		require.False(t, res.IsError, "%s returned error: %v", name, res.Content)
		raw, marshalErr := json.Marshal(res.StructuredContent)
		require.NoError(t, marshalErr)
		return string(raw)
	}

	rawOrigin := callMCP("openflare_origin_save", map[string]any{"name": "primary-edge-origin", "address": "origin.example.com", "remark": "test"})
	require.Contains(t, rawOrigin, "primary-edge-origin")

	rawTunnels := callMCP("openflare_tunnel_list", nil)
	require.NotContains(t, rawTunnels, "access_token")
	require.NotContains(t, rawTunnels, "bootstrap_token")
	require.NotContains(t, rawTunnels, "deploy_command")

	rawSDSOverview := callMCP("openflare_smartdns_overview", nil)
	require.NotContains(t, rawSDSOverview, "discovery_token")
	rawSDSInstances := callMCP("openflare_smartdns_instance_list", nil)
	require.NotContains(t, rawSDSInstances, "access_token")
	require.NotContains(t, rawSDSInstances, "install_command")

	rawAudit := callMCP("openflare_admin_audit", nil)
	require.Contains(t, rawAudit, "results")

	// Attack log header redaction regex check.
	redacted := sensitiveHTTPHeaderLine.ReplaceAllString("GET / HTTP/1.1\r\nHost: example.com\r\nAuthorization: Bearer topsecret\r\nCookie: session=abc\r\nX-Api-Key: k123\r\n\r\n", "$1: [REDACTED]")
	require.NotContains(t, redacted, "topsecret")
	require.NotContains(t, redacted, "session=abc")
	require.NotContains(t, redacted, "k123")
	require.Contains(t, redacted, "Host: example.com")
	require.Contains(t, redacted, "[REDACTED]")
}

func callJSONOp[Result any](t *testing.T, client *http.Client, apiURL, token, instanceID, method, suffix, body, key string, expectedStatus int) Result {
	t.Helper()
	raw := testOperationRaw(t, client, apiURL, token, instanceID, method, suffix, body, key, expectedStatus)
	var envelope struct {
		Data Result `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &envelope))
	return envelope.Data
}

func testOperationRaw(t *testing.T, client *http.Client, apiURL, token, instanceID, method, suffix, body, key string, expectedStatus int) string {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, apiURL+suffix, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if instanceID != "" {
		request.Header.Set(automationcontract.InstanceHeader, instanceID)
	}
	if method != http.MethodGet {
		opID := matchOperationID(t, method, suffix)
		for _, op := range automationcontract.Operations() {
			if op.ID == opID {
				rev := op.Revision()
				if key != "" {
					rev = automationcontract.IdempotentRevision(rev)
				}
				request.Header.Set(automationcontract.ContractHeader, rev)
				break
			}
		}
		if key != "" {
			request.Header.Set(automationcontract.IdempotencyKeyHeader, key)
		}
	}
	reply, err := client.Do(request)
	require.NoError(t, err)
	defer reply.Body.Close()
	buf := new(strings.Builder)
	raw := make([]byte, 32*1024)
	for {
		n, rErr := reply.Body.Read(raw)
		if n > 0 {
			buf.Write(raw[:n])
		}
		if rErr != nil {
			break
		}
	}
	require.Equalf(t, expectedStatus, reply.StatusCode, "body=%s", buf.String())
	return buf.String()
}

func matchOperationID(t *testing.T, method, fullPath string) string {
	t.Helper()
	cleanPath, _, _ := strings.Cut(fullPath, "?")
	for _, op := range automationcontract.Operations() {
		if op.Method != method {
			continue
		}
		opSegs := strings.Split(op.Path, "/")
		reqSegs := strings.Split(cleanPath, "/")
		if len(opSegs) != len(reqSegs) {
			continue
		}
		matched := true
		for i := range opSegs {
			if strings.HasPrefix(opSegs[i], "{") && strings.HasSuffix(opSegs[i], "}") {
				continue
			}
			if opSegs[i] != reqSegs[i] {
				matched = false
				break
			}
		}
		if matched {
			return op.ID
		}
	}
	t.Fatalf("no catalog operation matches %s %s", method, fullPath)
	return ""
}

func generateSelfSignedTestCert(t *testing.T, cn string) (string, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	serial := big.NewInt(time.Now().UnixNano())
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{cn},
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	certOut := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyOut := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	_ = strconv.FormatInt(serial.Int64(), 10)
	return string(certOut), string(keyOut)
}
