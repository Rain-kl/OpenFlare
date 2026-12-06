// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestTunnelAuthDistinguishesInvalidTokenFromDatabaseFailure(t *testing.T) {
	_, _ = setupTunnelTestDB(t)
	r := testhelper.NewTestGinEngine()
	r.GET("/agent", TunnelAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })

	invalid := httptest.NewRequest(http.MethodGet, "/agent", nil)
	invalid.Header.Set(protocol.HeaderTunnelToken, "not-a-real-token")
	invalidW := httptest.NewRecorder()
	r.ServeHTTP(invalidW, invalid)
	assert.Equal(t, http.StatusUnauthorized, invalidW.Code, invalidW.Body.String())

	db.SetDB(nil)
	failure := httptest.NewRequest(http.MethodGet, "/agent", nil)
	failure.Header.Set(protocol.HeaderTunnelToken, "not-a-real-token")
	failureW := httptest.NewRecorder()
	r.ServeHTTP(failureW, failure)
	assert.Equal(t, http.StatusInternalServerError, failureW.Code, failureW.Body.String())
	assert.Contains(t, failureW.Body.String(), errTunnelOperationFailed)
}
