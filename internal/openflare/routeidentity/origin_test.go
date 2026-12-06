// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package routeidentity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOriginAddressValidationAndFormatting(t *testing.T) {
	assert.Equal(t, "origin.example.com", NormalizeOriginAddress("  Origin.Example.COM  "))
	require.ErrorIs(t, ValidateOriginAddress(""), ErrOriginAddressRequired)
	for _, invalid := range []string{"http://origin.example.com", "origin.example.com/path", "[::1]", "-bad.example.com", "bad-.example.com"} {
		assert.ErrorIs(t, ValidateOriginAddress(invalid), ErrOriginAddressInvalid, invalid)
	}
	for _, valid := range []string{"203.0.113.10", "2001:db8::1", "origin-1.internal.example"} {
		assert.NoError(t, ValidateOriginAddress(valid), valid)
	}
	assert.Equal(t, "[2001:db8::1]:8443", JoinOriginHostPort("2001:db8::1", "8443"))
	assert.Equal(t, "origin.example.com:8080", JoinOriginHostPort("origin.example.com", "8080"))
}
