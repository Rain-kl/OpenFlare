// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package httpx

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBindJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.POST("/items", func(c *gin.Context) {
		var body struct {
			Name string `json:"name" binding:"required"`
		}
		if !BindJSON(c, &body) {
			return
		}
		c.JSON(http.StatusOK, response.OK(body.Name))
	})

	reqBad := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{}`))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	reqOK := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":"edge"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusOK, wOK.Code)

	var resp response.Response[string]
	require.NoError(t, json.Unmarshal(wOK.Body.Bytes(), &resp))
	require.Equal(t, "edge", resp.Data)
}

func TestIDParamHelpers(t *testing.T) {
	cOK, _ := newTestContext(http.MethodGet, "/items/7", gin.Params{{Key: "id", Value: "7"}})
	id, ok := IDParam(cOK)
	require.True(t, ok)
	require.Equal(t, uint(7), id)

	for _, raw := range []string{"", "0", "-1", "abc"} {
		cBad, _ := newTestContext(http.MethodGet, "/items/"+raw, gin.Params{{Key: "zoneId", Value: raw}})
		_, ok = NamedIDParam(cBad, "zoneId")
		require.False(t, ok)
		require.True(t, cBad.IsAborted())
	}
}

func TestAbortHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(response.ErrorHandlerMiddleware())
	r.GET("/missing", func(c *gin.Context) {
		AbortNotFoundIfMissing(c, gorm.ErrRecordNotFound, "not found")
	})
	r.GET("/bad", func(c *gin.Context) {
		AbortNotFoundIfMissing(c, errors.New("validation failed"), "not found")
	})
	r.GET("/ok", func(c *gin.Context) {
		if AbortNotFoundIfMissing(c, nil, "not found") || AbortBadRequestOnError(c, nil) {
			return
		}
		c.JSON(http.StatusOK, response.OKNil())
	})
	r.GET("/bad-request", func(c *gin.Context) {
		AbortBadRequestOnError(c, errors.New("bad input"))
	})

	for _, tc := range []struct {
		path string
		code int
	}{
		{path: "/missing", code: http.StatusNotFound},
		{path: "/bad", code: http.StatusBadRequest},
		{path: "/bad-request", code: http.StatusBadRequest},
		{path: "/ok", code: http.StatusOK},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		require.Equal(t, tc.code, w.Code, "path=%s", tc.path)
	}
}

func TestRegisterCollection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.RedirectTrailingSlash = false
	grp := r.Group("/resources")
	RegisterCollection(grp, http.MethodGet, func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for _, target := range []string{"/resources", "/resources/"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusOK, w.Code, "target=%s", target)
	}
}
