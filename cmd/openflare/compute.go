// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/spf13/cobra"
)

func computeCommand() *cobra.Command {
	const packArguments = 2
	compute := &cobra.Command{Use: "compute", Short: "Prepare OpenFlare function packages"}
	compute.AddCommand(&cobra.Command{
		Use: "pack COMPONENT OUTPUT", Short: "Package a compiled WASI HTTP Component",
		Args: cobra.ExactArgs(packArguments),
		RunE: func(command *cobra.Command, args []string) error {
			manifest, err := packCompute(args[0], args[1])
			if err != nil {
				return err
			}
			return json.NewEncoder(command.OutOrStdout()).Encode(manifest)
		},
	}, &cobra.Command{
		Use: "verify PACKAGE", Short: "Validate an OpenFlare function package",
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			manifest, err := verifyCompute(args[0])
			if err != nil {
				return err
			}
			return json.NewEncoder(command.OutOrStdout()).Encode(manifest)
		},
	})
	return compute
}

func packCompute(source, output string) (computepackage.Manifest, error) {
	input, err := os.Open(source) //nolint:gosec // The user selects the local component file.
	if err != nil {
		return computepackage.Manifest{}, err
	}
	defer func() { _ = input.Close() }()
	temp, err := os.CreateTemp(filepath.Dir(output), ".openflare-compute-*")
	if err != nil {
		return computepackage.Manifest{}, err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	manifest, buildErr := computepackage.Build(temp, input)
	closeErr := temp.Close()
	if buildErr != nil {
		return computepackage.Manifest{}, buildErr
	}
	if closeErr != nil {
		return computepackage.Manifest{}, closeErr
	}
	if err := os.Link(temp.Name(), output); err != nil {
		return computepackage.Manifest{}, fmt.Errorf("create deployment package: %w", err)
	}
	return manifest, nil
}

func verifyCompute(source string) (computepackage.Manifest, error) {
	input, err := os.Open(source) //nolint:gosec // The user selects the local deployment package.
	if err != nil {
		return computepackage.Manifest{}, err
	}
	defer func() { _ = input.Close() }()
	info, err := input.Stat()
	if err != nil {
		return computepackage.Manifest{}, err
	}
	return computepackage.Inspect(input, info.Size())
}
