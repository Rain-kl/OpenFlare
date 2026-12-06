// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIdempotencyReservationAndAudit(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		ctx := t.Context()
		entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var runs atomic.Int32
		operation := binding{Operation: automationcontract.Operation{
			ID: "test_write", Method: http.MethodPost, Path: "/test", Scope: "test:write", Effect: automationcontract.EffectWrite,
			Parameters: []automationcontract.Parameter{{Name: "password", In: automationcontract.LocationBody}},
		}, run: func(_ context.Context, _ identity, input map[string]string) (any, *operationError) {
			if runs.Add(1) == 1 {
				close(entered)
				<-release
			}
			return input, nil
		}}
		call := operationCall{
			operation: operation, actor: identity{userID: 42, username: "operator", scope: "test:write"},
			site: instance{secret: "test fixture secret with at least 32 bytes"}, transport: transportCLI, requestID: requestID(),
		}
		input := map[string]string{"password": "test-only-sensitive-value"}
		const key = "fixture-key"
		type invocation struct {
			result   any
			replayed bool
			failure  *operationError
		}
		var first invocation
		go func() {
			defer close(done)
			first.result, first.replayed, first.failure = call.execute(ctx, input, key, nil)
		}()
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
			<-done
		})
		select {
		case <-entered:
		case <-done:
			t.Fatalf("first write did not start: %+v", first.failure)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for the write")
		}

		retry := call
		retry.requestID = requestID()
		_, replayed, failure := retry.execute(ctx, input, key, nil)
		require.False(t, replayed)
		require.NotNil(t, failure)
		require.Equal(t, automationcontract.IdempotencyInProgress, failure.Code)

		close(release)
		<-done
		require.Nil(t, first.failure)
		require.False(t, first.replayed)

		retry.requestID, retry.transport = requestID(), transportMCP
		result, replayed, failure := retry.execute(ctx, input, key, nil)
		require.Nil(t, failure)
		require.True(t, replayed)
		require.Equal(t, first.result, result)

		retry.requestID = requestID()
		_, _, failure = retry.execute(ctx, map[string]string{"password": "different"}, key, nil)
		require.NotNil(t, failure)
		require.Equal(t, "IDEMPOTENCY_KEY_CONFLICT", failure.Code)
		require.EqualValues(t, 1, runs.Load())

		var row store.IdempotencyRow
		require.NoError(t, database.Take(&row, "key_hash = ?", digest(key)).Error)
		require.Equal(t, store.Succeeded, row.State)
		require.NotContains(t, row.Response, input["password"])
		require.NotContains(t, row.RequestHash, input["password"])

		yes := true
		audit, err := listAudit(ctx, store.AuditQuery{Transport: transportMCP, Replayed: &yes, Search: "operator"})
		require.NoError(t, err)
		require.Len(t, audit.Results, 1)
		require.Equal(t, http.StatusOK, audit.Results[0].StatusCode)
		require.Equal(t, digest(key), audit.Results[0].KeyHash)
		serialized, err := json.Marshal(audit)
		require.NoError(t, err)
		require.NotContains(t, string(serialized), input["password"])
	})
}

func TestIndeterminateReservationIsNeverTakenOverWithinRetention(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, _ *gorm.DB) {
		ctx := t.Context()
		runs := 0
		operation := binding{Operation: automationcontract.Operation{
			ID: "test_write", Method: http.MethodPost, Path: "/test", Scope: "test:write", Effect: automationcontract.EffectWrite,
		}, run: func(context.Context, identity, map[string]string) (any, *operationError) {
			runs++
			return "saved", nil
		}}
		call := operationCall{operation: operation, actor: identity{userID: 42, scope: "test:write"},
			transport: transportCLI, site: instance{secret: "test fixture secret with at least 32 bytes"}, requestID: requestID()}
		fingerprint, err := operation.FingerprintInput(nil)
		require.NoError(t, err)
		now := time.Now().UTC()
		stale := store.IdempotencyRow{
			UserID: call.actor.userID, OperationID: operation.ID, KeyHash: digest("crash-key"),
			RequestHash: call.site.sign("automation-idempotency-input", fingerprint), RequestID: requestID(),
			StartedAt: now.Add(-2 * processingWindow), ExpiresAt: now.Add(time.Hour), State: store.Processing,
		}
		_, acquired, err := store.Reserve(ctx, stale)
		require.NoError(t, err)
		require.True(t, acquired)
		_, _, failure := call.execute(ctx, nil, "crash-key", nil)
		require.NotNil(t, failure)
		require.Equal(t, automationcontract.OutcomeUnknown, failure.Code)
		require.Zero(t, runs)

		stale.KeyHash = digest("expired-key")
		stale.ExpiresAt = now.Add(-time.Minute)
		_, acquired, err = store.Reserve(ctx, stale)
		require.NoError(t, err)
		require.True(t, acquired)
		call.requestID = requestID()
		_, _, failure = call.execute(ctx, nil, "expired-key", nil)
		require.Nil(t, failure)
		require.Equal(t, 1, runs)
	})
}
