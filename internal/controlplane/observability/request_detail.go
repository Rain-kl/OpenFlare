// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// InspectRequestDetail requires a current administrative session verified by
// the caller. A missing audit write or an ambiguous parent never yields data.
func InspectRequestDetail(ctx context.Context, userID uint64, ip, requestID string) (*m.RequestProjection, int) {
	if userID == 0 || !protocol.ValidLogID(requestID) {
		return nil, http.StatusBadRequest
	}
	const uniqueLimit = 2
	var result *m.RequestProjection
	var status int32 = http.StatusNotFound
	err := logstore.WriteActive(ctx, func(ctx context.Context, st *logstore.Store) error {
		parents, err := st.AccessLogs.List(ctx, model.OpenFlareAccessLogQuery{RequestID: requestID, PageSize: uniqueLimit})
		if err != nil {
			return err
		}
		if len(parents) == 1 && parents[0].RequestID == requestID {
			result, err = st.AccessLogs.OpenRequestDetail(ctx, parents[0])
			switch {
			case err == nil && result != nil:
				status = http.StatusOK
			case errors.Is(err, logstore.ErrRequestDetailExpired):
				status = http.StatusGone
			case !errors.Is(err, logstore.ErrRequestDetailUnavailable):
				return err
			}
		}
		audit := m.UserAccessLog{
			ID: idgen.NextUint64ID(), UserID: userID, CreatedAt: time.Now().UTC(),
			Path: "/api/v1/d/access-logs/" + requestID + "/detail", Method: http.MethodGet, IP: ip, Status: status, Headers: "{}",
		}
		return st.UserAccessLogs.BatchInsert(ctx, []m.UserAccessLog{audit})
	})
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	if status != http.StatusOK || result == nil {
		return nil, int(status)
	}
	// The audit itself can be slower than the remaining time to live.
	if time.Now().UnixMicro() >= result.ExpiresAtUnixUs {
		return nil, http.StatusGone
	}
	return result, http.StatusOK
}
