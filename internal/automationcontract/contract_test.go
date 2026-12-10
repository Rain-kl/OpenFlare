// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automationcontract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOperationsReturnsIndependentCopy(t *testing.T) {
	first := Operations()
	require.NotEmpty(t, first)
	originalID := first[0].ID
	first[0].ID = "mutated"

	second := Operations()
	require.Equal(t, originalID, second[0].ID)
}

func TestOperationValidateAndTransportEncoding(t *testing.T) {
	op := Operation{
		ID:     "test_op",
		Method: "PATCH",
		Path:   "/sites/{site_id}/items",
		Scope:  "sites:write",
		Effect: EffectWrite,
		Parameters: []Parameter{
			{Name: "site_id", In: "path", Required: true, Schema: map[string]any{"type": SchemaString, "pattern": `^[1-9][0-9]*$`}},
			{Name: "limit", In: "query", Schema: map[string]any{"type": SchemaInteger, "minimum": float64(1), "maximum": float64(100)}},
			{Name: "enabled", In: LocationBody, Required: true, Schema: map[string]any{"type": SchemaBoolean}},
			{Name: "tags", In: LocationBody, Schema: map[string]any{
				"type":  SchemaArray,
				"items": map[string]any{"type": SchemaString, "minLength": float64(1)},
			}},
		},
	}

	target, err := op.PathAndQuery(map[string]string{
		"site_id": "42",
		"limit":   "10",
		"enabled": "true",
		"tags":    `["prod"]`,
	})
	require.NoError(t, err)
	require.Equal(t, "/sites/42/items?limit=10", target)

	body, err := op.JSONBody(map[string]string{
		"site_id": "42",
		"limit":   "10",
		"enabled": "true",
		"tags":    `["prod"]`,
	})
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, map[string]any{"enabled": true, "tags": []any{"prod"}}, decoded)

	require.Error(t, op.Validate(map[string]string{"site_id": "42"}))
	require.Error(t, op.Validate(map[string]string{"site_id": "0", "enabled": "true"}))
	require.Error(t, op.Validate(map[string]string{"site_id": "42", "limit": "101", "enabled": "true"}))
	require.Error(t, op.Validate(map[string]string{"site_id": "42", "enabled": "yes"}))
	require.Error(t, op.Validate(map[string]string{"site_id": "42", "enabled": "true", "extra": "x"}))
}

func TestOperationJSONInputStrictness(t *testing.T) {
	op := Operation{
		ID: "strict_input",
		Parameters: []Parameter{
			{Name: "name", In: LocationBody, Schema: map[string]any{"type": SchemaString}},
			{Name: "count", In: LocationBody, Schema: map[string]any{"type": SchemaInteger}},
			{Name: "enabled", In: LocationBody, Schema: map[string]any{"type": SchemaBoolean}},
			{Name: "items", In: LocationBody, Schema: map[string]any{
				"type": SchemaArray,
				"items": map[string]any{
					"type": SchemaString,
				},
			}},
		},
	}

	parsed, err := op.JSONInput(json.RawMessage(`{"name":"demo","count":3,"enabled":false,"items":["a","b"]}`))
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"name":    "demo",
		"count":   "3",
		"enabled": "false",
		"items":   `["a","b"]`,
	}, parsed)

	for _, bad := range []string{
		`{"name":"a","name":"b"}`,
		`{"count":"3"}`,
		`{"enabled":"true"}`,
		`{"unknown":1}`,
		`{"name":"ok"} trailing`,
		`[]`,
	} {
		_, err := op.JSONInput(json.RawMessage(bad))
		require.Error(t, err, "expected failure for %s", bad)
	}

	parsedNull, err := op.JSONInput(json.RawMessage(`null`))
	require.NoError(t, err)
	require.Empty(t, parsedNull)

	reqOp := Operation{ID: "req_input", Parameters: []Parameter{{Name: "id", In: "query", Required: true, Schema: map[string]any{"type": SchemaString}}}}
	_, err = reqOp.JSONInput(json.RawMessage(`null`))
	require.Error(t, err)
}

func TestStructuredArgumentLimitsAndHTTPOrigin(t *testing.T) {
	schema := map[string]any{
		"type":  SchemaArray,
		"items": map[string]any{"type": SchemaString},
	}
	require.NoError(t, validateStructuredArgument(`["a","b"]`, schema))
	require.Error(t, validateStructuredArgument(`[1]`, schema))
	intSchema := map[string]any{
		"type":  SchemaArray,
		"items": map[string]any{"type": SchemaInteger},
	}
	require.NoError(t, validateStructuredArgument(`[1,2]`, intSchema))
	require.Error(t, validateStructuredArgument(`["1"]`, intSchema))
	require.Error(t, validateStructuredArgument(`{"a":1,"a":2}`, map[string]any{"type": SchemaObject}))

	deep := strings.Repeat(`{"a":`, 35) + `1` + strings.Repeat(`}`, 35)
	require.Error(t, validateStructuredArgument(deep, map[string]any{"type": SchemaObject}))

	origin, err := HTTPOrigin("HTTPS://Panel.Example.com:443/")
	require.NoError(t, err)
	require.Equal(t, "https://panel.example.com", origin)

	customOrigin, err := HTTPOrigin("http://localhost:8080")
	require.NoError(t, err)
	require.Equal(t, "http://localhost:8080", customOrigin)

	for _, badOrigin := range []string{
		"ftp://example.com",
		"https://user:pass@example.com",
		"https://example.com/subpath",
		"https://example.com?a=1",
	} {
		_, err := HTTPOrigin(badOrigin)
		require.Error(t, err, "expected error for %s", badOrigin)
	}

	require.True(t, ShouldRedactRequestQuery(OAuthPath+"/token", ""))
	require.True(t, ShouldRedactRequestQuery("/login", OAuthPath+"/authorize?code=1"))
	require.False(t, ShouldRedactRequestQuery("/api/v1/automation/sites", ""))
}

func TestOperationTransportsSupport(t *testing.T) {
	defaultOp := Operation{ID: "default_op"}
	require.True(t, defaultOp.SupportsCLI())
	require.True(t, defaultOp.SupportsMCP())

	mcpOnly := Operation{ID: "mcp_only", Transports: []string{TransportMCP}}
	require.False(t, mcpOnly.SupportsCLI())
	require.True(t, mcpOnly.SupportsMCP())

	cliOnly := Operation{ID: "cli_only", Transports: []string{TransportCLI}}
	require.True(t, cliOnly.SupportsCLI())
	require.False(t, cliOnly.SupportsMCP())

	mcpCount, cliCount := 0, 0
	for _, op := range Operations() {
		require.True(t, op.SupportsCLI(), "operation %s must support CLI (MCP count must stay <= CLI)", op.ID)
		require.NotEmpty(t, op.CLI, "CLI-enabled operation %s must declare a CLI command", op.ID)
		cliCount++
		if op.SupportsMCP() {
			mcpCount++
		}
	}
	require.LessOrEqual(t, mcpCount, cliCount)
}
