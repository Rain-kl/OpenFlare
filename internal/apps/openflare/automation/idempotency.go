// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	idempotencyRetention = 24 * time.Hour
	processingWindow     = time.Minute
	maxReplayBody        = 256 << 10
	historyWriteTimeout  = 2 * time.Second
)

func unknownOutcome() *operationError {
	return &operationError{http.StatusConflict, automationcontract.OutcomeUnknown, "The original write may have completed. Verify the resource before submitting a new write."}
}

func (call operationCall) keyedWrite(ctx context.Context, input map[string]string, key string, entry store.AuditEntry) (any, bool, *operationError) {
	fingerprint, err := call.operation.FingerprintInput(input)
	if err != nil {
		return nil, false, invalidArguments(err)
	}
	now := time.Now().UTC()
	row := store.IdempotencyRow{
		UserID: call.actor.userID, OperationID: call.operation.ID, KeyHash: digest(key),
		RequestHash: call.site.sign("automation-idempotency-input", fingerprint),
		RequestID:   call.requestID, StartedAt: now, ExpiresAt: now.Add(idempotencyRetention), State: store.Processing,
	}

	existing, acquired, err := store.Reserve(ctx, row)
	if err != nil {
		return nil, false, operationFailed(ctx, "reserve idempotency key", err)
	}
	if !acquired {
		return call.replay(ctx, row, existing)
	}

	saveAudit(ctx, entry)
	result, failure := call.operation.runValidated(ctx, call.actor, input)
	state, snapshot := store.Unknown, ""
	switch {
	case failure == nil:
		result, snapshot, failure = call.sealResult(ctx, row, result)
		if snapshot != "" {
			state = store.Succeeded
		}
	case failure.Status >= 400 && failure.Status < 500 && failure.Code != errCodeNotFound:
		// Some operations reload the resource after committing and can return
		// NOT_FOUND if a concurrent operation deleted it.
		state = ""
	}

	// A closed client connection must not prevent an already executed write from
	// recording its result. If finalization fails, the reservation still blocks execution.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyWriteTimeout)
	defer cancel()
	if err := store.FinishReservation(saveCtx, row, state, snapshot); err != nil {
		logger.ErrorF(saveCtx, "Automation request_id=%s finalize write: %v", call.requestID, err)
	}
	return result, false, failure
}

func (call operationCall) sealResult(ctx context.Context, row store.IdempotencyRow, result any) (json.RawMessage, string, *operationError) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, "", operationFailed(ctx, "serialize write response", err)
	}
	if len(encoded) > maxReplayBody {
		return encoded, "", nil
	}
	snapshot, err := util.Encrypt(call.snapshotKey(row), string(encoded))
	if err != nil {
		logger.ErrorF(ctx, "Automation request_id=%s encrypt write response: %v", call.requestID, err)
	}
	return encoded, snapshot, nil
}

func (call operationCall) snapshotKey(row store.IdempotencyRow) string {
	return digest(call.site.sign("automation-idempotency-response", row.RequestID))
}

func (call operationCall) replay(ctx context.Context, current, existing store.IdempotencyRow) (any, bool, *operationError) {
	if existing.RequestHash != current.RequestHash {
		return nil, false, &operationError{http.StatusConflict, "IDEMPOTENCY_KEY_CONFLICT", "This idempotency key was used with different arguments."}
	}
	if existing.State == store.Succeeded {
		plain, err := util.Decrypt(call.snapshotKey(existing), existing.Response)
		if err == nil {
			return json.RawMessage(plain), true, nil
		}
		logger.ErrorF(ctx, "Automation request_id=%s decrypt write response: %v", call.requestID, err)
	}
	if existing.State == store.Processing && current.StartedAt.Sub(existing.StartedAt) < processingWindow {
		return nil, false, &operationError{http.StatusConflict, automationcontract.IdempotencyInProgress, "A write with this idempotency key is still being processed."}
	}
	return nil, false, unknownOutcome()
}

func requestKey(values []string) (string, *operationError) {
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 || !automationcontract.ValidIdempotencyKey(values[0]) {
		return "", invalidArguments(errors.New("Idempotency-Key must contain 1 to 128 letters, numbers, dots, underscores or hyphens"))
	}
	return values[0], nil
}
