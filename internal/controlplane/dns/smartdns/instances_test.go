// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRegisterDNSInstanceRejectsDiscoveryTokenInstanceIDReuse(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()

	created, err := CreateInstance(ctx, InstanceInput{Name: "edge-dns", ListenAddr: ":53"})
	require.NoError(t, err)
	require.NotEmpty(t, created.AccessToken)

	_, err = RegisterDNSInstance(ctx, nil, protocol.DNSInstanceRegisterRequest{
		InstanceID: created.InstanceID,
		Name:       "hijack",
	})
	require.Error(t, err)
	var le *domainError
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusConflict, le.status)
	assert.Equal(t, errInstanceIDExists, le.message)

	stored, err := store.GetDNSInstanceByInstanceID(ctx, created.InstanceID)
	require.NoError(t, err)
	assert.Equal(t, created.AccessToken, stored.AccessToken, "token must not be reissued through discovery auth")
}

func TestRegisterDNSInstanceAuthenticatedRefreshKeepsTokenAndDeleteRaceMaps404(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, _ *gorm.DB) {
		testInstanceCredentialsAndIsolation(t)
	})
}

func testInstanceCredentialsAndIsolation(t *testing.T) {
	t.Helper()
	ctx := t.Context()

	created, err := CreateInstance(ctx, InstanceInput{Name: "edge-dns-refresh", ListenAddr: ":53"})
	require.NoError(t, err)
	stored, err := AuthenticateInstance(ctx, created.AccessToken)
	require.NoError(t, err)

	resp, err := RegisterDNSInstance(ctx, stored, protocol.DNSInstanceRegisterRequest{
		Version:    "1.4.0",
		PublicAddr: "203.0.113.99",
	})
	require.NoError(t, err)
	assert.Equal(t, created.AccessToken, resp.AccessToken)

	rotated, err := RotateInstanceToken(ctx, created.ID)
	require.NoError(t, err)
	require.NotEqual(t, created.AccessToken, rotated.AccessToken)
	_, err = AuthenticateInstance(ctx, created.AccessToken)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, err = QuarantineInstance(ctx, created.ID, "maintenance")
	require.NoError(t, err)
	isolated, err := AuthenticateInstance(ctx, rotated.AccessToken)
	require.NoError(t, err)
	require.True(t, isolated.IsQuarantined())
	_, err = RegisterDNSInstance(ctx, isolated, protocol.DNSInstanceRegisterRequest{Version: "dev"})
	require.EqualError(t, err, InstanceQuarantinedMessage)
	_, err = RecordDNSHeartbeat(ctx, isolated, protocol.DNSHeartbeatRequest{})
	require.EqualError(t, err, InstanceQuarantinedMessage)

	require.NoError(t, DeleteInstance(ctx, created.ID))
	var le *domainError
	err = DeleteInstance(ctx, created.ID)
	require.Error(t, err)
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusNotFound, le.status)
	assert.Equal(t, errInstanceNotFound, le.message)

	// The embedded instance must stay protected.
	embedded := &store.Instance{
		InstanceID: embeddedInstanceID, Name: "embedded", Mode: model.DNSInstanceModeEmbedded,
	}
	require.NoError(t, store.CreateDNSInstance(ctx, embedded))
	err = DeleteInstance(ctx, embedded.ID)
	require.Error(t, err)
	require.True(t, errors.As(err, &le))
	assert.Equal(t, http.StatusBadRequest, le.status)
}

func TestInstanceRemoteUpdateBatchAndHeartbeatReceipts(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	testhelper.SetupLogStoresForTest(t)
	ctx := t.Context()
	first, err := CreateInstance(ctx, InstanceInput{Name: "first"})
	require.NoError(t, err)
	second, err := CreateInstance(ctx, InstanceInput{Name: "second"})
	require.NoError(t, err)
	heartbeat := func(id uint, req protocol.DNSHeartbeatRequest) *protocol.DNSHeartbeatResponse {
		stored, loadErr := store.GetDNSInstanceByID(ctx, id)
		require.NoError(t, loadErr)
		row, loadErr := AuthenticateInstance(ctx, stored.AccessToken)
		require.NoError(t, loadErr)
		resp, reportErr := RecordDNSHeartbeat(ctx, row, req)
		require.NoError(t, reportErr)
		return resp
	}
	capable := protocol.DNSHeartbeatRequest{RemoteUpdateSupported: true}
	heartbeat(first.ID, capable)
	input := InstanceUpdateInput{InstanceIDs: []uint{first.ID, second.ID}, Channel: "canary"}
	_, err = RequestInstanceUpdates(ctx, input)
	var conflict *domainError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, http.StatusConflict, conflict.StatusCode())
	assert.Nil(t, heartbeat(first.ID, capable).Update, "rejected batch must leave both nodes unchanged")

	heartbeat(second.ID, capable)
	result, err := RequestInstanceUpdates(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, 2, result.Queued)
	firstCommand := heartbeat(first.ID, capable).Update
	require.NotNil(t, firstCommand)
	assert.Equal(t, "canary", firstCommand.Channel)
	require.NotNil(t, heartbeat(second.ID, capable).Update)
	_, err = RequestInstanceUpdates(ctx, input)
	require.ErrorAs(t, err, &conflict)

	capable.UpdateReceipt = &protocol.DNSUpdateReceipt{ID: firstCommand.ID, Status: model.DNSUpdateRunning}
	assert.Nil(t, heartbeat(first.ID, capable).Update)
	capable.UpdateReceipt.Status = model.DNSUpdateSucceeded
	heartbeat(first.ID, capable)
	capable.UpdateReceipt.Status = model.DNSUpdateFailed
	heartbeat(first.ID, capable)
	instance, err := store.GetDNSInstanceByID(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, model.DNSUpdateSucceeded, instance.UpdateStatus, "a terminal receipt is immutable")
}
