// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	cppages "github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
)

func newPagesTestRouter() http.Handler {
	r := testhelper.NewTestGinEngine()
	r.GET("/pages", ListProjectsHandler)
	r.POST("/pages", CreateProjectHandler)
	r.GET("/pages/:id", GetProjectHandler)
	return r
}

func doPagesRequest(router http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
	var body bytes.Buffer
	if payload != nil {
		_ = json.NewEncoder(&body).Encode(payload)
	}
	req := httptest.NewRequest(method, path, &body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestPagesHandlerErrorMappingAndDBSanitization(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	router := newPagesTestRouter()

	invalid := doPagesRequest(router, http.MethodPost, "/pages", Input{Name: "  "})
	assert.Equal(t, http.StatusBadRequest, invalid.Code, invalid.Body.String())
	assert.Contains(t, invalid.Body.String(), cppages.ErrPagesNameRequired)

	missing := doPagesRequest(router, http.MethodGet, "/pages/99999", nil)
	assert.Equal(t, http.StatusNotFound, missing.Code, missing.Body.String())
	assert.Contains(t, missing.Body.String(), cppages.ErrPagesProjectNotFound)

	db.SetDB(nil)
	failure := doPagesRequest(router, http.MethodGet, "/pages", nil)
	assert.Equal(t, http.StatusInternalServerError, failure.Code, failure.Body.String())
	assert.Contains(t, failure.Body.String(), cppages.ErrPagesOperationFailed)
	assert.NotContains(t, failure.Body.String(), "database")
}
