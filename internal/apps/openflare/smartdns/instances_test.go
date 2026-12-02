// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterDNSInstanceRejectsDiscoveryTokenInstanceIDReuse(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateInstance(ctx, InstanceInput{Name: "edge-dns", ListenAddr: ":53"})
	require.NoError(t, err)
	require.NotEmpty(t, created.AccessToken)

	_, err = RegisterDNSInstance(ctx, nil, protocol.DNSInstanceRegisterRequest{
		InstanceID: created.InstanceID,
		Name:       "hijack",
	})
	require.Error(t, err)
	var le *logicError
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusConflict, le.status)
	assert.Equal(t, errInstanceIDExists, le.msg)

	stored, err := repository.GetDNSInstanceByInstanceID(ctx, created.InstanceID)
	require.NoError(t, err)
	assert.Equal(t, created.AccessToken, stored.AccessToken, "token must not be reissued through discovery auth")
}

func TestRegisterDNSInstanceAuthenticatedRefreshKeepsTokenAndDeleteRaceMaps404(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	ctx := context.Background()

	created, err := CreateInstance(ctx, InstanceInput{Name: "edge-dns-refresh", ListenAddr: ":53"})
	require.NoError(t, err)
	stored, err := repository.GetDNSInstanceByID(ctx, created.ID)
	require.NoError(t, err)

	resp, err := RegisterDNSInstance(ctx, stored, protocol.DNSInstanceRegisterRequest{
		Version:    "1.4.0",
		PublicAddr: "203.0.113.99",
	})
	require.NoError(t, err)
	assert.Equal(t, created.AccessToken, resp.AccessToken)

	require.NoError(t, DeleteInstance(ctx, created.ID))
	var le *logicError
	err = DeleteInstance(ctx, created.ID)
	require.Error(t, err)
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusNotFound, le.status)
	assert.Equal(t, errInstanceNotFound, le.msg)

	// The embedded instance must stay protected.
	embedded := &model.OpenFlareDNSInstance{
		InstanceID: embeddedInstanceID, Name: "embedded", Mode: model.DNSInstanceModeEmbedded,
	}
	require.NoError(t, repository.CreateDNSInstance(ctx, embedded))
	err = DeleteInstance(ctx, embedded.ID)
	require.Error(t, err)
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusBadRequest, le.status)
}
