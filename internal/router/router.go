// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/health"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	router_root "github.com/Rain-kl/OpenFlare/internal/router/root"
	v1 "github.com/Rain-kl/OpenFlare/internal/router/v1"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-contrib/sessions/redis"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

const httpReadHeaderTimeout = 10 * time.Second

// Serve 启动 HTTP API 服务。onStarted 仅会在 HTTP 地址成功绑定后调用。
func Serve(ctx context.Context, onStarted func()) error {
	if config.Config.App.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	// Legacy OpenFlare list endpoints register both /resource and /resource/; disable auto slash redirects.
	r.RedirectTrailingSlash = false
	r.Use(gin.Recovery())
	r.Use(health.TrackHTTP())
	r.Use(corsMiddleware())
	r.Use(sessions.Sessions(config.Config.App.SessionCookieName, initSessionStore()))
	r.Use(otelgin.Middleware(config.Config.App.AppName, otelgin.WithFilter(shouldTraceRequest)), errorHandlerMiddleware(), loggerMiddleware(), demoModeMiddleware())

	registerRoutes(r) //nolint:contextcheck // route middleware reads c.Request.Context() per request, not Serve's lifecycle ctx

	srv := &http.Server{
		Addr:              config.Config.App.Addr,
		Handler:           r,
		ReadHeaderTimeout: httpReadHeaderTimeout,
	}
	srv.RegisterOnShutdown(lifecycle.BeginShutdown)

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", config.Config.App.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", config.Config.App.Addr, err)
	}
	if onStarted != nil {
		onStarted()
	}

	serveErr := make(chan error, 1)
	util.Go(func() {
		log.Printf("[API] server listening on %s\n", config.Config.App.Addr)
		serveErr <- srv.Serve(listener)
	})

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve API: %w", err)
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(config.Config.App.GracefulShutdownTimeout)*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("[API] server forced to shutdown: %v\n", err)
	}

	log.Println("[API] server exited")
	return nil
}

func isOperationalProbePath(path string) bool {
	prefix := config.Config.App.APIPrefix
	return path == prefix+"/health" || path == prefix+"/readyz" || path == "/readyz" || path == "/metrics"
}

func isSiteAuthPath(path string) bool {
	return strings.HasPrefix(path, config.Config.App.APIPrefix+"/v1/site-auth/")
}

func shouldTraceRequest(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return true
	}
	return !isOperationalProbePath(req.URL.Path) && !isSiteAuthPath(req.URL.Path)
}

func initSessionStore() sessions.Store {
	cfg := config.Config.Redis
	if !cfg.Enabled {
		log.Println("[API] Redis is disabled, using cookie-backed session store")
		sessionStore := cookie.NewStore([]byte(config.Config.App.SessionSecret))
		sessionStore.Options(oauth.GetSessionOptions(config.Config.App.SessionAge))
		return sessionStore
	}

	sessionAddr := "localhost:6379"
	if len(cfg.Addrs) > 0 {
		sessionAddr = cfg.Addrs[0]
	}

	sessionStore, err := redis.NewStoreWithDB(
		cfg.MinIdleConn,
		"tcp",
		sessionAddr,
		cfg.Username,
		cfg.Password,
		strconv.Itoa(cfg.DB),
		[]byte(config.Config.App.SessionSecret),
	)
	if err != nil {
		log.Fatalf("[API] init session store failed: %v\n", err)
	}

	if cfg.KeyPrefix != "" {
		if err := redis.SetKeyPrefix(sessionStore, cfg.KeyPrefix+"session:"); err != nil {
			log.Printf("[API] set session key prefix failed: %v\n", err)
		}
	}

	sessionStore.Options(oauth.GetSessionOptions(config.Config.App.SessionAge))
	return sessionStore
}

func registerRoutes(r *gin.Engine) {
	// Register custom root routes, Swagger, and frontend serving
	router_root.RegisterRootRoutes(r)

	apiGroup := r.Group(config.Config.App.APIPrefix)
	{
		apiV1Router := apiGroup.Group("/v1")
		{
			v1.RegisterV1Routes(apiV1Router, apiGroup)
		}
	}
}
