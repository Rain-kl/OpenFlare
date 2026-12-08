// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package exec

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func TestStatusHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	cases := []struct {
		name         string
		enableShell  bool
		demoMode     bool
		wantEnabled  bool
		wantDemoMode bool
	}{
		{name: "disabled by default", enableShell: false, demoMode: false, wantEnabled: false, wantDemoMode: false},
		{name: "enabled at startup", enableShell: true, demoMode: false, wantEnabled: true, wantDemoMode: false},
		{name: "demo mode forces disabled", enableShell: true, demoMode: true, wantEnabled: false, wantDemoMode: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config.Config.EnableWebShell = tc.enableShell
			config.Config.DemoMode = tc.demoMode

			router := testhelper.NewTestGinEngine()
			router.GET("/api/v1/d/remote-exec/status", StatusHandler)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/d/remote-exec/status", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			var envelope struct {
				ErrorMsg string     `json:"error_msg"`
				Data     StatusView `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if envelope.ErrorMsg != "" {
				t.Fatalf("unexpected error_msg: %q", envelope.ErrorMsg)
			}
			if envelope.Data.Enabled != tc.wantEnabled || envelope.Data.DemoMode != tc.wantDemoMode {
				t.Fatalf("got %+v, want enabled=%v demo_mode=%v", envelope.Data, tc.wantEnabled, tc.wantDemoMode)
			}
		})
	}
}

func TestExecuteAndGetTaskHandlers(t *testing.T) {
	_, _ = setupExecTestEnv(t)

	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	store := cookie.NewStore([]byte("test-session-secret-0123456789ab"))
	router := testhelper.NewTestGinEngine(sessions.Sessions("test_session", store))
	router.POST("/api/v1/d/remote-exec", ExecuteHandler)
	router.GET("/api/v1/d/remote-exec/tasks/:task_id", GetTaskHandler)

	config.Config.DemoMode = false
	config.Config.EnableWebShell = false

	execReq := httptest.NewRequest(http.MethodPost, "/api/v1/d/remote-exec", bytes.NewBufferString(`{"command":"id","clients":["node-1"]}`))
	execReq.Header.Set("Content-Type", "application/json")
	execRec := httptest.NewRecorder()
	router.ServeHTTP(execRec, execReq)
	if execRec.Code != http.StatusForbidden {
		t.Fatalf("ExecuteHandler disabled status = %d, want %d; body = %s", execRec.Code, http.StatusForbidden, execRec.Body.String())
	}

	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/v1/d/remote-exec/tasks/missing-task", nil))
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("GetTaskHandler missing status = %d, want %d; body = %s", getRec.Code, http.StatusNotFound, getRec.Body.String())
	}
}
