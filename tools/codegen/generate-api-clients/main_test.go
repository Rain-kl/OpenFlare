// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testSpec() swaggerDoc {
	return swaggerDoc{
		Paths: map[string]map[string]swaggerOp{
			"/api/v1/d/items/{id}": {
				"get": {
					OperationID: "itemsGet",
					Tags:        []string{"items"},
					Summary:     "Get item",
					Parameters: []swaggerParam{
						{Name: "id", In: "path", Type: "integer", Required: true},
					},
					Responses: map[string]swaggerRespEntry{
						"200": {
							Schema: &swaggerSchema{
								AllOf: []*swaggerSchema{
									{Ref: "#/definitions/github_com_Rain-kl_OpenFlare_internal_shared_response.Any"},
									{
										Type: "object",
										Properties: map[string]*swaggerSchema{
											"data": {Ref: "#/definitions/pkg_a.Item"},
										},
									},
								},
							},
						},
					},
				},
			},
			"/api/v1/agent/items/ws": {
				"get": {
					Tags: []string{"item-agent"},
				},
			},
			"/api/v1/agent/items/sync": {
				"post": {
					OperationID: "itemAgentSync",
					Tags:        []string{"item-agent"},
					Summary:     "Sync items",
					Parameters: []swaggerParam{
						{Name: "X-Item-Token", In: "header", Type: "string", Required: true},
						{Name: "body", In: "body", Schema: &swaggerSchema{Ref: "#/definitions/pkg_a.Item"}},
					},
					Responses: map[string]swaggerRespEntry{
						"200": {
							Schema: &swaggerSchema{
								AllOf: []*swaggerSchema{
									{Ref: "#/definitions/github_com_Rain-kl_OpenFlare_internal_shared_response.Any"},
									{
										Type: "object",
										Properties: map[string]*swaggerSchema{
											"data": {Ref: "#/definitions/pkg_b.Item"},
										},
									},
								},
							},
						},
					},
				},
			},
			"/api/v1/agent/items/snapshot": {
				"get": {
					OperationID: "itemAgentSnapshot",
					Tags:        []string{"item-agent"},
					Parameters: []swaggerParam{
						{Name: "If-None-Match", In: "header", Type: "string", Required: false},
					},
				},
			},
		},
		Definitions: map[string]*swaggerSchema{
			"pkg_a.Item": {
				Type:     "object",
				Required: []string{"id"},
				Properties: map[string]*swaggerSchema{
					"id":   {Type: "integer"},
					"type": {Type: "string", Enum: []any{"a", "b"}},
					"meta": {Ref: "#/definitions/pkg_a.Meta"},
				},
			},
			"pkg_b.Item": {
				Type: "object",
				Properties: map[string]*swaggerSchema{
					"ok": {Type: "boolean"},
				},
			},
			"pkg_a.Meta": {
				Type: "object",
				Properties: map[string]*swaggerSchema{
					"labels": {
						Type:                 "object",
						AdditionalProperties: map[string]any{"type": "string"},
					},
				},
			},
		},
	}
}

func TestGenerateTypeScriptAndRust(t *testing.T) {
	spec := testSpec()

	tsBytes, err := generateTypeScript(spec, tsTargetConfig{
		Name:            "items",
		Tag:             "items",
		ClassName:       "ItemsGeneratedApi",
		Output:          "out.ts",
		APIClientImport: "../core/api-client",
	})
	if err != nil {
		t.Fatalf("generateTypeScript failed: %v", err)
	}
	tsOut := string(tsBytes)
	for _, want := range []string{
		"export interface Item",
		"type?: 'a' | 'b';",
		"export class ItemsGeneratedApi",
		"static async get(",
		"`/api/v1/d/items/${encodeURIComponent(String(id))}`",
		"apiClient.get<ApiResponse<Item>>",
	} {
		if !strings.Contains(tsOut, want) {
			t.Errorf("typescript output missing %q:\n%s", want, tsOut)
		}
	}

	rustBytes, err := generateRust(spec, rustTargetCfg{
		Name:             "item-agent",
		Tag:              "item-agent",
		Module:           "item_agent",
		Output:           "out.rs",
		ExcludePaths:     []string{"/api/v1/agent/items/ws"},
		RawResponsePaths: []string{"/api/v1/agent/items/snapshot"},
	})
	if err != nil {
		t.Fatalf("generateRust failed: %v", err)
	}
	rustOut := string(rustBytes)
	for _, want := range []string{
		"pub struct AItem",
		"pub struct BItem",
		"pub r#type: Option<String>,",
		"pub meta: Option<Meta>,",
		"BTreeMap<String, String>",
		"pub const PATH_SYNC: &str = \"/api/v1/agent/items/sync\";",
		"pub const HEADER_X_ITEM_TOKEN: &str = \"X-Item-Token\";",
		"pub async fn sync(",
		"pub fn snapshot_request(",
	} {
		if !strings.Contains(rustOut, want) {
			t.Errorf("rust output missing %q:\n%s", want, rustOut)
		}
	}
	if strings.Contains(rustOut, "/ws") {
		t.Errorf("excluded ws path leaked into rust output:\n%s", rustOut)
	}
}

func TestMissingOperationIDFails(t *testing.T) {
	spec := testSpec()
	_, err := generateRust(spec, rustTargetCfg{
		Name:   "item-agent",
		Tag:    "item-agent",
		Module: "item_agent",
		Output: "out.rs",
	})
	if err == nil || !strings.Contains(err.Error(), "missing operationId") {
		t.Fatalf("expected missing operationId error, got %v", err)
	}
}

func TestRunCheckModeDetectsDrift(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "swagger.json")
	cfgPath := filepath.Join(dir, "api-clients.json")
	tsOut := filepath.Join(dir, "items.ts")

	rawSpec, _ := json.Marshal(testSpec())
	if err := os.WriteFile(specPath, rawSpec, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config{
		SchemaVersion: 1,
		Spec:          specPath,
		TypeScript: []tsTargetConfig{{
			Name:            "items",
			Tag:             "items",
			ClassName:       "ItemsGeneratedApi",
			Output:          tsOut,
			APIClientImport: "../core/api-client",
		}},
	}
	rawCfg, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := run(cfgPath, "", false); err != nil {
		t.Fatalf("initial generate failed: %v", err)
	}
	if err := run(cfgPath, "", true); err != nil {
		t.Fatalf("check after generate should pass: %v", err)
	}
	if err := os.WriteFile(tsOut, bytes.Repeat([]byte("x"), 10), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(cfgPath, "", true); err == nil {
		t.Fatal("check should detect drift after modifying generated file")
	}
}
