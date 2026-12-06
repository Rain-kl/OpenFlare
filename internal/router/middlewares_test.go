// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestCORSMiddleware(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	gin.SetMode(gin.TestMode)

	clearConfigCache := func() {
		if err := settings.InvalidateAllSystemConfigCaches(context.Background()); err != nil {
			t.Fatalf("InvalidateAllSystemConfigCaches() error = %v", err)
		}
	}

	t.Run("missing server_address configuration returns no CORS headers", func(t *testing.T) {
		clearConfigCache()
		if err := dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyServerAddress).Update("value", "").Error; err != nil {
			t.Fatalf("failed to update config: %v", err)
		}
		clearConfigCache()

		r := gin.New()
		r.Use(corsMiddleware())
		r.GET("/test", func(c *gin.Context) {
			c.String(http.StatusOK, "ok")
		})

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "http://attacker.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w.Code)
		}
		if val := w.Header().Get("Access-Control-Allow-Origin"); val != "" {
			t.Errorf("expected empty Access-Control-Allow-Origin header, got %q", val)
		}
		if val := w.Header().Get("Access-Control-Allow-Credentials"); val != "" {
			t.Errorf("expected empty Access-Control-Allow-Credentials header, got %q", val)
		}
	})

	t.Run("matching server_address allows origin, preflight, and credential headers", func(t *testing.T) {
		clearConfigCache()
		if err := dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyServerAddress).Update("value", "https://trusted.com, http://localhost:3000/").Error; err != nil {
			t.Fatalf("failed to update config: %v", err)
		}
		clearConfigCache()

		r := gin.New()
		r.Use(corsMiddleware())
		r.GET("/test", func(c *gin.Context) {
			c.String(http.StatusOK, "ok")
		})

		req1 := httptest.NewRequest(http.MethodGet, "/test", nil)
		req1.Header.Set("Origin", "https://trusted.com")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)

		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w1.Code)
		}
		if val := w1.Header().Get("Access-Control-Allow-Origin"); val != "https://trusted.com" {
			t.Errorf("expected Access-Control-Allow-Origin 'https://trusted.com', got %q", val)
		}
		if val := w1.Header().Get("Access-Control-Allow-Credentials"); val != "true" {
			t.Errorf("expected Access-Control-Allow-Credentials 'true', got %q", val)
		}

		req2 := httptest.NewRequest(http.MethodOptions, "/test", nil)
		req2.Header.Set("Origin", "http://localhost:3000")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)

		if w2.Code != http.StatusNoContent {
			t.Fatalf("expected 204 No Content on OPTIONS, got %d", w2.Code)
		}
		if val := w2.Header().Get("Access-Control-Allow-Origin"); val != "http://localhost:3000" {
			t.Errorf("expected Access-Control-Allow-Origin 'http://localhost:3000', got %q", val)
		}
	})

	t.Run("non-matching origin is denied CORS headers", func(t *testing.T) {
		clearConfigCache()
		if err := dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyServerAddress).Update("value", "https://trusted.com").Error; err != nil {
			t.Fatalf("failed to update config: %v", err)
		}
		clearConfigCache()

		r := gin.New()
		r.Use(corsMiddleware())
		r.GET("/test", func(c *gin.Context) {
			c.String(http.StatusOK, "ok")
		})

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "https://attacker.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w.Code)
		}
		if val := w.Header().Get("Access-Control-Allow-Origin"); val != "" {
			t.Errorf("expected empty Access-Control-Allow-Origin header, got %q", val)
		}
	})
}

func TestLoggerMiddlewareSetsErrorSpanOnBadStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(trace.NewNoopTracerProvider()) })

	r := gin.New()
	r.Use(otelgin.Middleware("openflare-test", otelgin.WithTracerProvider(tp)), loggerMiddleware())
	r.GET("/fail", func(c *gin.Context) {
		c.Status(http.StatusBadRequest)
	})
	r.GET("/ok", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	wFail := httptest.NewRecorder()
	r.ServeHTTP(wFail, httptest.NewRequest(http.MethodGet, "/fail", nil))

	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "/ok", nil))

	spans := sr.Ended()
	if len(spans) != 2 {
		t.Fatalf("ended spans = %d, want 2", len(spans))
	}
	if spans[0].Status().Code != codes.Error || spans[0].Status().Description != "400" {
		t.Fatalf("fail span status = (%v, %q), want (Error, \"400\")", spans[0].Status().Code, spans[0].Status().Description)
	}
	if spans[1].Status().Code == codes.Error {
		t.Fatalf("ok span status unexpectedly marked Error")
	}
}

func TestAutomationQueryRedactionContract(t *testing.T) {
	if !automationcontract.ShouldRedactRequestQuery(automationcontract.OAuthPath+"/authorize", "") {
		t.Fatal("expected automation OAuth route query to be redacted")
	}
	if !automationcontract.ShouldRedactRequestQuery("/login", automationcontract.OAuthPath+"/authorize?code=secret") {
		t.Fatal("expected automation OAuth login callback query to be redacted")
	}
	if automationcontract.ShouldRedactRequestQuery("/login", "/dashboard") {
		t.Fatal("did not expect standard login callback query to be redacted")
	}
}
