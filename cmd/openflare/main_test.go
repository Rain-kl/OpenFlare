// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestComputePackageCommands(t *testing.T) {
	directory := t.TempDir()
	component := filepath.Join(directory, "candidate.wasm")
	archive := filepath.Join(directory, "candidate.zip")
	const componentHeader = "\x00asm\x0d\x00\x01\x00"
	require.NoError(t, os.WriteFile(component, []byte(componentHeader), 0o600))
	run := func(args ...string) (string, error) {
		t.Helper()
		command := rootCommand()
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetArgs(append([]string{"compute"}, args...))
		err := command.ExecuteContext(t.Context())
		return output.String(), err
	}
	built, err := run("pack", component, archive)
	require.NoError(t, err)
	_, err = run("pack", component, archive)
	require.ErrorIs(t, err, os.ErrExist)
	verified, err := run("verify", archive)
	require.NoError(t, err)
	require.JSONEq(t, built, verified)
}

func TestSiteCommandUsesDefaultOrNamedConnection(t *testing.T) {
	const instanceID = "of_cli_test"
	var captured *http.Request
	var body []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		captured = request
		body, _ = io.ReadAll(request.Body)
		writer.Header().Set(automationcontract.InstanceHeader, instanceID)
		_, _ = io.WriteString(writer, `{"error_msg":"","data":{"state":"saved_on_controller"}}`)
	}))
	t.Cleanup(server.Close)
	previous := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = previous })
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	require.NoError(t, storeProfile("production", connectionProfile{
		Origin: server.URL, Prefix: "/api", InstanceID: instanceID,
		Token: oauthTokens{AccessToken: "test-access", ExpiresAt: time.Now().Add(time.Minute)},
	}))

	invoke := func(arguments ...string) (string, error) {
		command := rootCommand()
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetErr(&output)
		command.SetArgs(arguments)
		err := command.ExecuteContext(t.Context())
		return output.String(), err
	}
	args := []string{"site", "create", "--site-name", "Example", "--enable-https", "false", "--domain-record-ids", `["42"]`, "--upstreams", `["https://origin.example.com"]`}
	_, err := invoke(args...)
	require.ErrorContains(t, err, `profile "default" is not signed in`)
	require.NoError(t, storeProfile(defaultProfile, connectionProfile{
		Origin: server.URL, Prefix: "/api", InstanceID: instanceID,
		Token: oauthTokens{AccessToken: "default-access", ExpiresAt: time.Now().Add(time.Minute)},
	}))
	_, err = invoke(append(append([]string{}, args...), "--profile", "production", "--site-name", "Duplicate")...)
	require.ErrorContains(t, err, "only be specified once")
	_, err = invoke(append(append([]string{}, args...), "--profile", "production", "--profile", "staging")...)
	require.ErrorContains(t, err, "only be specified once")
	require.Nil(t, captured)
	output, err := invoke(args...)
	require.NoError(t, err)
	require.JSONEq(t, `{"state":"saved_on_controller"}`, output)
	require.Equal(t, http.MethodPost, captured.Method)
	require.Equal(t, "/api/v1/automation/sites", captured.URL.Path)
	require.Equal(t, instanceID, captured.Header.Get(automationcontract.InstanceHeader))
	require.Equal(t, "Bearer default-access", captured.Header.Get("Authorization"))
	require.NotEmpty(t, captured.Header.Get(automationcontract.ContractHeader))
	require.JSONEq(t, `{"site_name":"Example","enable_https":false,"domain_record_ids":["42"],"upstreams":["https://origin.example.com"]}`, string(body))
	_, err = invoke(append(args, "--profile", "production")...)
	require.NoError(t, err)
	require.Equal(t, "Bearer test-access", captured.Header.Get("Authorization"))
}

func TestCLIRegistersAllOperations(t *testing.T) {
	root := rootCommand()
	for _, op := range automationcontract.Operations() {
		require.Truef(t, op.SupportsCLI(), "operation %s must support CLI", op.ID)
		fields := strings.Fields(op.CLI)
		cmd, rest, err := root.Find(fields)
		require.NoErrorf(t, err, "resolve CLI %q for %s", op.CLI, op.ID)
		require.Emptyf(t, rest, "leftover args %v resolving %q", rest, op.CLI)
		require.Equalf(t, fields[len(fields)-1], cmd.Name(), "matched cmd for %q", op.CLI)
	}
	for _, sub := range [][]string{{"compute", "pack"}, {"compute", "verify"}} {
		cmd, rest, err := root.Find(sub)
		require.NoError(t, err)
		require.Empty(t, rest)
		require.Equal(t, sub[1], cmd.Name())
	}
}

func TestSmartDNSPolicyCommandsSendExpectedRequests(t *testing.T) {
	const instanceID = "of_cli_dns_test"
	var method, path string
	var body []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		body, _ = io.ReadAll(request.Body)
		writer.Header().Set(automationcontract.InstanceHeader, instanceID)
		_, _ = io.WriteString(writer, `{"error_msg":"","data":{"state":"validated"}}`)
	}))
	t.Cleanup(server.Close)
	previous := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = previous })
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	require.NoError(t, storeProfile(defaultProfile, connectionProfile{
		Origin: server.URL, Prefix: "/api", InstanceID: instanceID,
		Token: oauthTokens{AccessToken: "dns-access", ExpiresAt: time.Now().Add(time.Minute)},
	}))

	invoke := func(arguments ...string) error {
		command := rootCommand()
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetErr(&output)
		command.SetArgs(arguments)
		return command.ExecuteContext(t.Context())
	}

	configJSON := `{"graph":{"nodes":[{"id":"in","type":"input"},{"id":"act","type":"action","data":{"mode":"smart"}},{"id":"out","type":"output"}],"edges":[{"id":"e1","source":"in","target":"act"},{"id":"e2","source":"act","target":"out"}]}}`
	require.NoError(t, invoke("smartdns", "policy-save", "--dry-run", "true", "--name", "Custom Policy", "--strategy-type", "custom", "--scope-domains", `["app.example.com"]`, "--config", configJSON))
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/api/v1/automation/smartdns/policies", path)
	require.JSONEq(t, `{"dry_run":true,"name":"Custom Policy","strategy_type":"custom","scope_domains":["app.example.com"],"config":`+configJSON+`}`, string(body))

	require.NoError(t, invoke("smartdns", "policy-delete", "--policy-id", "7"))
	require.Equal(t, http.MethodDelete, method)
	require.Equal(t, "/api/v1/automation/smartdns/policies/7", path)
}
