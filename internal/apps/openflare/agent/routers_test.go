// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAgentReportRouter(nodeID string) *gin.Engine {
	r := testhelper.NewTestGinEngine()
	group := r.Group("/agent", func(c *gin.Context) {
		c.Set(agentNodeContextKey, &cpnode.OpenFlareNode{NodeID: nodeID, Engine: enginePingora})
		c.Next()
	})
	group.POST("/apply-logs", ReportApplyLogHandler)
	return r
}

func doApplyLogRequest(router http.Handler, payload protocol.ApplyLogPayload) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/agent/apply-logs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAgentReportApplyLogErrorMappingAndDBSanitization(t *testing.T) {
	cleanup := setupAgentAuthTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.OpenFlareApplyLog{}, &fixtures.ConfigVersion{}))

	router := newAgentReportRouter("edge-apply-test")

	invalid := doApplyLogRequest(router, protocol.ApplyLogPayload{Result: "success"})
	assert.Equal(t, http.StatusBadRequest, invalid.Code, invalid.Body.String())
	assert.Contains(t, invalid.Body.String(), errVersionRequired)

	badResult := doApplyLogRequest(router, protocol.ApplyLogPayload{Version: "1.0.0", Result: "bogus"})
	assert.Equal(t, http.StatusBadRequest, badResult.Code, badResult.Body.String())
	assert.Contains(t, badResult.Body.String(), errInvalidApplyResult)

	ok := doApplyLogRequest(router, protocol.ApplyLogPayload{Version: "1.0.0", Result: "success"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())

	db.SetDB(nil)
	failure := doApplyLogRequest(router, protocol.ApplyLogPayload{Version: "1.0.0", Result: "success"})
	assert.Equal(t, http.StatusInternalServerError, failure.Code, failure.Body.String())
	assert.Contains(t, failure.Body.String(), errAgentOperationFailed)
	assert.NotContains(t, failure.Body.String(), "database")
}
