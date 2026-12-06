// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"errors"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"

	"github.com/Rain-kl/OpenFlare/internal/shared"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"

	otel_trace "github.com/Rain-kl/OpenFlare/pkg/trace"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type loginRequiredAuditLog struct {
	UserID     uint64 `json:"user_id"`
	Username   string `json:"username"`
	ClientIP   string `json:"client_ip"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	RequestURI string `json:"request_uri"`
	UserAgent  string `json:"user_agent"`
	Referer    string `json:"referer"`
}

func getUserByToken(ctx context.Context, tokenStr string) (*identity.User, *identity.AccessToken, error) {
	tokenHash := identity.HashToken(tokenStr)
	tokenRecord, err := identity.GetAccessTokenByHash(ctx, tokenHash)
	if err != nil {
		return nil, nil, err
	}
	user, err := identity.GetActiveUserByID(db.WithPrimaryReads(ctx), tokenRecord.UserID)
	if err != nil {
		return nil, nil, err
	}
	return &user, &tokenRecord, nil
}

var demoViewerAdminIDCache struct {
	mu      sync.RWMutex
	db      *gorm.DB
	adminID uint64
	loaded  bool
}

func newSyntheticDemoViewer(adminID uint64) *identity.User {
	return &identity.User{
		ID:       adminID,
		Username: "demo",
		Nickname: "Demo Viewer",
		IsActive: true,
		IsAdmin:  true,
	}
}

func resolveDemoViewer(ctx context.Context) *identity.User {
	conn := db.DB(ctx)
	var adminID uint64
	if conn != nil {
		demoViewerAdminIDCache.mu.RLock()
		if demoViewerAdminIDCache.loaded && demoViewerAdminIDCache.db == conn {
			adminID = demoViewerAdminIDCache.adminID
			demoViewerAdminIDCache.mu.RUnlock()
			return newSyntheticDemoViewer(adminID)
		}
		demoViewerAdminIDCache.mu.RUnlock()

		if id, err := identity.SingleActiveAdminID(ctx); err == nil && id > 0 {
			adminID = id
		} else if firstAdmin, err := identity.GetFirstAdminUser(ctx); err == nil && firstAdmin.Username != systemUsername {
			adminID = firstAdmin.ID
		}

		if adminID > 0 {
			demoViewerAdminIDCache.mu.Lock()
			demoViewerAdminIDCache.db = conn
			demoViewerAdminIDCache.adminID = adminID
			demoViewerAdminIDCache.loaded = true
			demoViewerAdminIDCache.mu.Unlock()
		}
	}
	return newSyntheticDemoViewer(adminID)
}

// GetUserFromRequest 校验 Access Token 或 Session 并返回用户对象，如果未登录或用户失效则返回 error
func GetUserFromRequest(c *gin.Context) (*identity.User, error) {
	if config.Config != nil && config.Config.DemoMode {
		return nil, errors.New("demo mode active")
	}
	ctx := c.Request.Context()

	// check token in headers
	tokenStr := c.GetHeader("X-Access-Token")
	if tokenStr == "" {
		authHeader := c.GetHeader("Authorization")
		if len(authHeader) > 7 && authHeader[:7] == "Bearer " {
			tokenStr = authHeader[7:]
		}
	}

	// 优先使用 Access Token 鉴权
	if tokenStr != "" {
		if user, tokenRecord, err := getUserByToken(ctx, tokenStr); err == nil {
			// 强行阻止 system 用户任何会话/Token 鉴权通过
			if user.Username == systemUsername {
				return nil, errors.New("system user is not allowed to login")
			}
			SetToContext(c, TokenAuthKey, true)
			SetToContext(c, TokenAdminKey, tokenRecord.IsAdmin)
			return user, nil
		}
	}

	// 降级使用 Session 鉴权
	userID := GetUserIDFromContext(c)
	if userID <= 0 {
		return nil, errors.New("unauthorized")
	}

	user, err := GetCachedUser(ctx, userID)
	if err != nil || !user.IsActive {
		// load user from db to make sure is active
		dbUser, loadErr := identity.GetActiveUserByID(ctx, userID)
		if loadErr != nil {
			return nil, loadErr
		}
		user = &dbUser
		SetCachedUser(ctx, userID, user)
	}

	// 密码哈希校验：当用户存在本地密码时，要求 Session 中的密码哈希必须与当前数据库中一致
	if user.Password != "" {
		session := sessions.Default(c)
		sessionHash, _ := session.Get(PasswordHashKey).(string)
		if sessionHash != user.Password {
			return nil, errors.New("session expired due to password change")
		}
	}

	// set keys in context for session auth
	SetToContext(c, TokenAuthKey, false)
	SetToContext(c, TokenAdminKey, false)

	// 强行阻止 system 用户任何会话/Token 鉴权通过
	if user.Username == systemUsername {
		return nil, errors.New("system user is not allowed to login")
	}

	return user, nil
}

// LoginRequired 返回登录鉴权中间件，校验 Access Token 或 Session
func LoginRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		// init trace
		ctx, span := otel_trace.Start(c.Request.Context(), "LoginRequired")
		defer span.End()

		if config.Config != nil && config.Config.DemoMode {
			SetToContext(c, TokenAuthKey, false)
			SetToContext(c, TokenAdminKey, false)
			SetToContext(c, UserObjKey, resolveDemoViewer(ctx))
			c.Next()
			return
		}

		user, err := GetUserFromRequest(c)
		if err != nil {
			response.AbortUnauthorized(c, shared.UnAuthorized)
			return
		}

		// log
		LogForAudit(ctx, user, c)

		// set user info
		SetToContext(c, UserObjKey, user)

		// next
		c.Next()
	}
}

// DisallowTokenAuth 拒绝使用 Access Token 进行身份验证的请求访问该端点
func DisallowTokenAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if tokenAuth, _ := GetFromContext[bool](c, TokenAuthKey); tokenAuth {
			response.AbortForbidden(c, ErrTokenAuthNotAllowed)
			return
		}
		c.Next()
	}
}
