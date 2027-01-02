// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Command generate-api-clients derives typed TypeScript and Rust API clients from Swagger 2.0.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

const (
	defaultConfigPath = "tools/codegen/api-clients.json"
	dirMode           = 0o750
	fileMode          = 0o600
)

type config struct {
	SchemaVersion int              `json:"schemaVersion"`
	Spec          string           `json:"spec"`
	TypeScript    []tsTargetConfig `json:"typescript"`
	Rust          []rustTargetCfg  `json:"rust"`
}

type tsTargetConfig struct {
	Name             string   `json:"name"`
	Tag              string   `json:"tag"`
	ClassName        string   `json:"className"`
	Output           string   `json:"output"`
	APIClientImport  string   `json:"apiClientImport"`
	ExcludePaths     []string `json:"excludePaths"`
	RawResponsePaths []string `json:"rawResponsePaths"`
}

type rustTargetCfg struct {
	Name             string   `json:"name"`
	Tag              string   `json:"tag"`
	Module           string   `json:"module"`
	Feature          string   `json:"feature"`
	Output           string   `json:"output"`
	ExcludePaths     []string `json:"excludePaths"`
	RawResponsePaths []string `json:"rawResponsePaths"`
}

func main() {
	configPath := flag.String("config", defaultConfigPath, "Path to api-clients manifest")
	specOverride := flag.String("spec", "", "Override Swagger 2.0 JSON spec path")
	check := flag.Bool("check", false, "Check that generated files match disk without writing")
	flag.Parse()

	if err := run(*configPath, *specOverride, *check); err != nil {
		log.Fatal(err)
	}
}

func run(configPath, specOverride string, check bool) error {
	rawCfg, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config %s: %w", configPath, err)
	}
	var cfg config
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		return fmt.Errorf("parse config %s: %w", configPath, err)
	}
	if cfg.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schemaVersion %d (expected 1)", cfg.SchemaVersion)
	}
	specPath := cfg.Spec
	if specOverride != "" {
		specPath = specOverride
	}
	if specPath == "" {
		return errors.New("spec path is required")
	}

	rawSpec, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read spec %s: %w", specPath, err)
	}
	var spec swaggerDoc
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		return fmt.Errorf("parse spec %s: %w", specPath, err)
	}

	outputs, err := generateAll(spec, cfg)
	if err != nil {
		return err
	}

	for _, out := range outputs {
		if check {
			current, err := os.ReadFile(out.path)
			if err != nil {
				return fmt.Errorf("generated file missing or unreadable (%s): %w; run make swagger", out.path, err)
			}
			if !bytes.Equal(current, out.content) {
				return fmt.Errorf("generated client is stale (%s): run make swagger", out.path)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out.path), dirMode); err != nil {
			return fmt.Errorf("mkdir %s: %w", filepath.Dir(out.path), err)
		}
		if err := os.WriteFile(out.path, out.content, fileMode); err != nil {
			return fmt.Errorf("write %s: %w", out.path, err)
		}
	}
	return nil
}

type generatedFile struct {
	path    string
	content []byte
}

func generateAll(spec swaggerDoc, cfg config) ([]generatedFile, error) {
	files := make([]generatedFile, 0, len(cfg.TypeScript)+len(cfg.Rust))
	for _, target := range cfg.TypeScript {
		content, err := generateTypeScript(spec, target)
		if err != nil {
			return nil, fmt.Errorf("typescript target %s: %w", target.Name, err)
		}
		files = append(files, generatedFile{path: target.Output, content: content})
	}
	for _, target := range cfg.Rust {
		content, err := generateRust(spec, target)
		if err != nil {
			return nil, fmt.Errorf("rust target %s: %w", target.Name, err)
		}
		files = append(files, generatedFile{path: target.Output, content: content})
	}
	return files, nil
}
