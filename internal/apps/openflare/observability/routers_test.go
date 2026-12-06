// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/assert"
)

func TestObservabilityHandlerRejectsInvalidStatusCode(t *testing.T) {
	r := testhelper.NewTestGinEngine()
	r.GET("/access-logs", GetAccessLogsHandler)

	invalid := httptest.NewRequest(http.MethodGet, "/access-logs?status_code=999", nil)
	invalidW := httptest.NewRecorder()
	r.ServeHTTP(invalidW, invalid)
	assert.Equal(t, http.StatusBadRequest, invalidW.Code, invalidW.Body.String())
	assert.Contains(t, invalidW.Body.String(), errInvalidStatusCode)
}
