// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package apply_log

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/assert"
)

func TestApplyLogHandlerErrorMappingAndDBSanitization(t *testing.T) {
	cleanup := setupApplyLogTestDB(t)
	defer cleanup()

	r := testhelper.NewTestGinEngine()
	r.GET("/apply-logs", GetApplyLogs)
	r.POST("/apply-logs/cleanup", CleanupApplyLogs)

	invalidBody, _ := json.Marshal(CleanupInput{RetentionDays: 99999})
	invalidReq := httptest.NewRequest(http.MethodPost, "/apply-logs/cleanup", bytes.NewReader(invalidBody))
	invalidReq.Header.Set("Content-Type", "application/json")
	invalidW := httptest.NewRecorder()
	r.ServeHTTP(invalidW, invalidReq)
	assert.Equal(t, http.StatusBadRequest, invalidW.Code, invalidW.Body.String())
	assert.Contains(t, invalidW.Body.String(), errRetentionDaysOutOfRange)

	db.SetDB(nil)
	failureW := httptest.NewRecorder()
	r.ServeHTTP(failureW, httptest.NewRequest(http.MethodGet, "/apply-logs", nil))
	assert.Equal(t, http.StatusInternalServerError, failureW.Code, failureW.Body.String())
	assert.Contains(t, failureW.Body.String(), errApplyLogOperation)
	assert.NotContains(t, failureW.Body.String(), "database")
}
