//go:build !unix

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import "os"

func mmapReadOnlyFile(path string) ([]byte, func() error, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is resolved inside configured netintel directory
	if err != nil {
		return nil, nil, err
	}
	return data, nil, nil
}

func fileIdentity(_ os.FileInfo) uint64 {
	return 0
}
