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

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	infratask "github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/stretchr/testify/require"
)

func TestCatalogOperationsAndSecurityBoundaries(t *testing.T) {
	ops := automationcontract.Operations()
	require.GreaterOrEqual(t, len(ops), 240)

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
	for _, op := range ops {
		_, ok := bound[op.ID]
		require.Truef(t, ok, "operation %s missing handler binding", op.ID)
		for _, prefix := range excludedPrefixes {
			require.Falsef(t, strings.HasPrefix(op.Path, prefix), "excluded path leaked: %s", op.Path)
		}
		require.Falsef(t, strings.HasSuffix(op.Path, "/content"), "sensitive cert content path leaked: %s", op.Path)
		if strings.HasSuffix(op.Path, "/deploy") {
			require.Equalf(t, "openflare_compute_deploy", op.ID, "unexpected /deploy endpoint: %s", op.Path)
		}
	}
}

func TestExpandedDomainOperationsAndSecretRedactions(t *testing.T) {
	cloudflare.RegisterTasks()
	server, _ := automationTestServer(t, false)
	client := server.Client()
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar, _ = cookiejar.New(nil)

	const redirect = "http://127.0.0.1:4321/callback"
	apiURL := server.URL + "/api/v1/automation"
	rest := authorizeTestClient(t, client, server.URL, cliClientID, redirect, apiURL, "", "operate")
	info := testOperation[ConnectionInfo](t, client, apiURL, rest.AccessToken, "", http.MethodGet, "/connection", "", "", http.StatusOK)

	// Origin CRUD round trip.
	createdOrigin := callJSONOp[OriginWriteResult](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/origins",
		`{"name":"primary-edge-origin","address":"origin.example.com","remark":"test"}`, requestID(), http.StatusOK)
	require.Equal(t, "primary-edge-origin", createdOrigin.Origin.Name)

	// Certificate creation redacts cert/key PEM in response and detail read.
	certPEM, keyPEM := generateSelfSignedTestCert(t, "tls.example.com")
	createCertPayload, err := json.Marshal(CertificateManualBody{
		Name:    "test-cert",
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	})
	require.NoError(t, err)
	rawCertResp := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/certificates", string(createCertPayload), requestID(), http.StatusOK)
	require.NotContains(t, rawCertResp, "PRIVATE KEY")
	require.NotContains(t, rawCertResp, "BEGIN CERTIFICATE")

	// Node tag CRUD round trip.
	createdTag := callJSONOp[NodeTagWriteResult](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/node-tags",
		`{"name":"ap-east","slug":"ap-east","default_weight":"1.5"}`, requestID(), http.StatusOK)
	require.Equal(t, "ap-east", createdTag.Tag.Slug)
	callJSONOp[NodeTagDeleted](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodDelete, "/node-tags/"+createdTag.Tag.TagID, "", requestID(), http.StatusOK)

	// Tunnel create redacts access_token, bootstrap_token, deploy_command.
	rawTunnelResp := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/tunnels",
		`{"name":"office-mesh"}`, requestID(), http.StatusOK)
	require.NotContains(t, rawTunnelResp, "access_token")
	require.NotContains(t, rawTunnelResp, "bootstrap_token")
	require.NotContains(t, rawTunnelResp, "deploy_command")

	// SmartDNS settings & instance create redact discovery_token, access_token, install_command.
	rawSDSSettings := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/smartdns/settings", "", "", http.StatusOK)
	require.NotContains(t, rawSDSSettings, "discovery_token")
	rawSDSInst := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/smartdns/instances",
		`{"name":"dns-sg","public_addr":"198.51.100.10"}`, requestID(), http.StatusOK)
	require.NotContains(t, rawSDSInst, "access_token")
	require.NotContains(t, rawSDSInst, "install_command")

	// Safe business options: allowlist works, sensitive option keys are rejected.
	callJSONOp[PlatformActionState](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPatch, "/options",
		`{"options":[{"key":"agent_heartbeat_interval","value":"15"}]}`, requestID(), http.StatusOK)
	rawOpts := testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/options", "", "", http.StatusOK)
	require.Contains(t, rawOpts, "agent_heartbeat_interval")
	require.NotContains(t, rawOpts, "agent_discovery_token")
	require.NotContains(t, rawOpts, "uptime_kuma_password")
	testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPatch, "/options",
		`{"options":[{"key":"agent_discovery_token","value":"leak"}]}`, requestID(), http.StatusBadRequest)

	// Safe admin status & internal-only task rejection.
	adminStatus := callJSONOp[AdminSystemStatus](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/admin/status", "", "", http.StatusOK)
	require.Greater(t, adminStatus.NumGoroutine, 0)

	taskTypes := callJSONOp[AdminTaskTypeList](t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodGet, "/admin/tasks/types", "", "", http.StatusOK)
	for _, meta := range taskTypes.Results {
		registered := infratask.GetTaskMeta(meta.Type)
		require.NotNil(t, registered)
		require.False(t, registered.InternalOnly)
	}
	testOperationRaw(t, client, apiURL, rest.AccessToken, info.InstanceID, http.MethodPost, "/admin/tasks/dispatch",
		`{"task_type":"cloudflare:sync_member","payload":"{}"}`, requestID(), http.StatusBadRequest)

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
