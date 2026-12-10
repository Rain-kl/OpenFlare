// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/stretchr/testify/require"
)

func TestNormalizeTransportsEnforcesCLICoverage(t *testing.T) {
	got, err := normalizeTransports(nil)
	require.NoError(t, err)
	require.Equal(t, []string{automationcontract.TransportCLI, automationcontract.TransportMCP}, got)

	cliOnly, err := normalizeTransports([]string{automationcontract.TransportCLI})
	require.NoError(t, err)
	require.Equal(t, []string{automationcontract.TransportCLI}, cliOnly)

	_, err = normalizeTransports([]string{automationcontract.TransportMCP})
	require.ErrorContains(t, err, "must include cli")

	_, err = normalizeTransports([]string{automationcontract.TransportCLI, automationcontract.TransportCLI})
	require.ErrorContains(t, err, "duplicate")
}
