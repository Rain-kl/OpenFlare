// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	gsessions "github.com/gorilla/sessions"
	"gorm.io/gorm"
)

// GetUserIDFromSession 从 Session 中提取用户 ID（兼容 uint64/int/int64/float64 序列化值）。
func GetUserIDFromSession(s sessions.Session) uint64 {
	raw := s.Get(UserIDKey)
	switch v := raw.(type) {
	case uint64:
		return v
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case int:
		if v > 0 {
			return uint64(v)
		}
	case int64:
		if v > 0 {
			return uint64(v)
		}
	}
	return 0
}

// GetUserIDFromContext 从 Gin Context 的 Session 中提取用户 ID
func GetUserIDFromContext(c *gin.Context) uint64 {
	session := sessions.Default(c)
	return GetUserIDFromSession(session)
}

func ensureSessionToken(s sessions.Session) (string, bool) {
	token, ok := s.Get(SessionTokenKey).(string)
	if !ok || token == "" {
		token = uuid.NewString()
		s.Set(SessionTokenKey, token)
		return token, true
	}
	return token, false
}

func hashSessionToken(token string) string {
	h := sha256.New()
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

func rotateSessionID(s sessions.Session) {
	if inner, ok := s.(interface{ Session() *gsessions.Session }); ok {
		if sess := inner.Session(); sess != nil {
			sess.ID = ""
		}
	}
}

// CurrentUserID returns the authenticated request user ID stored by auth middleware.
func CurrentUserID(c *gin.Context) (uint64, bool) {
	user, ok := GetFromContext[*identity.User](c, UserObjKey)
	if !ok || user == nil || user.ID == 0 {
		return 0, false
	}
	return user.ID, true
}

// SetLoginSession writes the authenticated user into a freshly rotated session.
func SetLoginSession(ctx context.Context, c *gin.Context, user *identity.User, extras ...map[string]any) error {
	session := sessions.Default(c)
	session.Clear()
	rotateSessionID(session)

	session.Set(UserIDKey, user.ID)
	session.Set(UserNameKey, user.Username)
	session.Set(PasswordHashKey, user.Password)
	if len(extras) > 0 {
		for key, value := range extras[0] {
			session.Set(key, value)
		}
	}

	maxAge := config.Config.App.SessionAge
	isSessionCookie := false

	ttlHours, err := settings.GetIntByKey(ctx, model.ConfigKeyLoginSessionTTLHours)
	if err == nil {
		switch {
		case ttlHours == -1:
			maxAge = 10 * 365 * 24 * 3600
		case ttlHours > 0:
			maxAge = ttlHours * 3600
		case ttlHours == 0:
			isSessionCookie = true
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[OAuth] Failed to read %s, using configured SessionAge: %v", model.ConfigKeyLoginSessionTTLHours, err)
	}
	session.Options(GetSessionOptions(maxAge))

	if err := session.Save(); err != nil {
		return err
	}

	if isSessionCookie {
		StripCookieMaxAgeAndExpires(c.Writer.Header(), config.Config.App.SessionCookieName)
	}

	return nil
}

// ClearLoginSession 清除当前登录会话并失效对应的进程/分布式用户缓存。
func ClearLoginSession(ctx context.Context, c *gin.Context) error {
	session := sessions.Default(c)
	userID := GetUserIDFromSession(session)
	username := session.Get(UserNameKey)
	if userID > 0 {
		logger.InfoF(ctx, "[LoginAudit] user logged out: %v, ID: %d, IP: %s", username, userID, c.ClientIP())
		InvalidateCachedUser(ctx, userID)
	}
	session.Options(GetSessionOptions(-1))
	session.Clear()
	return session.Save()
}
