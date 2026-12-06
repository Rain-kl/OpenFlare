// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newComputeTestRouter(userID uint64) http.Handler {
	r := testhelper.NewTestGinEngine()
	r.Use(func(c *gin.Context) {
		if userID != 0 {
			oauth.SetToContext(c, oauth.UserObjKey, &identity.User{ID: userID, Username: "op", IsActive: true})
		}
		c.Next()
	})
	r.GET("/compute", ListProjectsHandler)
	r.POST("/compute", CreateProjectHandler)
	return r
}

func TestComputeProjectHandlers(t *testing.T) {
	testdb.OpenMigratedSQLite(t)

	unauth := newComputeTestRouter(0)
	body, _ := json.Marshal(projectInput{Name: "edge-worker"})
	req := httptest.NewRequest(http.MethodPost, "/compute", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	unauth.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	auth := newComputeTestRouter(1001)
	badReq := httptest.NewRequest(http.MethodPost, "/compute", bytes.NewReader([]byte(`{"name":"  "}`)))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	auth.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)

	okReq := httptest.NewRequest(http.MethodPost, "/compute", bytes.NewReader(body))
	okReq.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	auth.ServeHTTP(okRec, okReq)
	require.Equal(t, http.StatusOK, okRec.Code)

	listRec := httptest.NewRecorder()
	auth.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/compute", nil))
	require.Equal(t, http.StatusOK, listRec.Code)
	require.Contains(t, listRec.Body.String(), "edge-worker")
}
