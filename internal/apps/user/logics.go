// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package user

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/template"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/mail"
	pkgu "github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

type registerRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Code        string `json:"code"`
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

type sendEmailCodeRequest struct {
	Email string `json:"email" binding:"required,email"`
	Scene string `json:"scene" binding:"required"`
}

type updateProfileRequest struct {
	Nickname  string `json:"nickname"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
	Bio       string `json:"bio"`
	Phone     string `json:"phone"`
	Gender    string `json:"gender"`
	Website   string `json:"website"`
	Location  string `json:"location"`
}

type createTokenRequest struct {
	Name    string `json:"name"`
	IsAdmin bool   `json:"is_admin"`
}

type tokenResponse struct {
	Token  string               `json:"token"`
	Record identity.AccessToken `json:"record"`
}

// LoginEmailVerificationStatus 登录邮箱验证的处理结果。
type LoginEmailVerificationStatus int

const (
	// LoginEmailVerificationPassed 验证通过，可继续登录流程。
	LoginEmailVerificationPassed LoginEmailVerificationStatus = iota
	// LoginEmailVerificationPending 需要用户输入邮箱验证码。
	LoginEmailVerificationPending
	// LoginEmailVerificationRejected 验证被拒绝（验证码错误、临时码提示等）。
	LoginEmailVerificationRejected
)

// LoginEmailVerificationResult 登录邮箱验证的业务结果。
type LoginEmailVerificationResult struct {
	Status  LoginEmailVerificationStatus
	Message string
}

type loginOutcome struct {
	User               *identity.User
	NeedChangePassword bool
}

const (
	loginFailLimitKeyFormat = "login:fail:%s"
	loginFailLimitMax       = 20
	loginFailLimitWindow    = 10 * time.Minute
)

func loginFailLimitKey(ip string) string {
	return fmt.Sprintf(loginFailLimitKeyFormat, strings.TrimSpace(ip))
}

func loginAttemptsBlocked(ctx context.Context, ip string) bool {
	if db.Redis == nil {
		return false
	}
	n, err := db.Redis.Get(ctx, db.PrefixedKey(loginFailLimitKey(ip))).Int()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			logger.WarnF(ctx, "[User] Failed to read login attempt counter for IP %s: %v", ip, err)
		}
		return false
	}
	return n >= loginFailLimitMax
}

func recordFailedLogin(ctx context.Context, ip string) {
	if db.Redis == nil {
		return
	}
	key := db.PrefixedKey(loginFailLimitKey(ip))
	n, err := db.Redis.Incr(ctx, key).Result()
	if err != nil {
		logger.WarnF(ctx, "[User] Failed to record failed login for IP %s: %v", ip, err)
		return
	}
	if n == 1 {
		if expireErr := db.Redis.Expire(ctx, key, loginFailLimitWindow).Err(); expireErr != nil {
			logger.WarnF(ctx, "[User] Failed to expire login fail counter for IP %s: %v", ip, expireErr)
		}
	}
}

func clearFailedLogins(ctx context.Context, ip string) {
	if db.Redis == nil {
		return
	}
	if err := db.Redis.Del(ctx, db.PrefixedKey(loginFailLimitKey(ip))).Err(); err != nil {
		logger.WarnF(ctx, "[User] Failed to clear login fail counter for IP %s: %v", ip, err)
	}
}

func readBoolConfig(ctx context.Context, key string, defaultVal bool) bool {
	enabled, err := settings.GetBoolByKey(ctx, key)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[User] Failed to read config %s, using default=%v: %v", key, defaultVal, err)
		}
		return defaultVal
	}
	return enabled
}

func loadSMTPConfig(ctx context.Context) (mail.Config, bool) {
	readKey := func(key string) string {
		sc, err := settings.GetSystemConfigByKey(ctx, key)
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.WarnF(ctx, "[User] Failed to read SMTP config %s: %v", key, err)
			}
			return ""
		}
		return strings.TrimSpace(sc.Value)
	}

	host := readKey(model.ConfigKeySMTPHost)
	portRaw := readKey(model.ConfigKeySMTPPort)
	username := readKey(model.ConfigKeySMTPUsername)
	password := readKey(model.ConfigKeySMTPPassword)
	if host == "" || portRaw == "" || username == "" || password == "" {
		return mail.Config{}, false
	}

	port, err := strconv.Atoi(portRaw)
	if err != nil || port <= 0 {
		port = 587
	}
	return mail.Config{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
	}, true
}

func isSMTPConfigured(ctx context.Context) bool {
	_, ok := loadSMTPConfig(ctx)
	return ok
}

func generateVerificationCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(verificationCodeRange))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()+verificationCodeOffset), nil
}

func getEmailCodeKey(scene, email string) string {
	return fmt.Sprintf("email_code:%s:%s", scene, email)
}

func getEmailCooldownKey(scene, email string) string {
	return fmt.Sprintf("email_code:cooldown:%s:%s", scene, email)
}

func sendEmailVerificationCode(ctx context.Context, email, scene, templateName string) error {
	if !isSMTPConfigured(ctx) {
		return badRequestError(errSMTPConfigIncomplete)
	}
	if db.Redis == nil {
		logger.ErrorF(ctx, "[User] Redis client is nil when sending email code")
		return internalError(errGenerateEmailCodeFailed)
	}

	code, err := generateVerificationCode()
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to generate verification code: %v", err)
		return badRequestError(errGenerateEmailCodeFailed)
	}
	codeKey := getEmailCodeKey(scene, email)
	cooldownKey := getEmailCooldownKey(scene, email)

	tmpl, err := template.Lookup(ctx, templateName)
	if err != nil {
		logger.ErrorF(ctx, "[User] Email template %q unavailable: %v", templateName, err)
		return badRequestError(errEmailTemplateUnavailable)
	}
	emailSubject, emailBody, err := tmpl.Render(map[string]any{"Code": code})
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to render template %q: %v", templateName, err)
		return badRequestError(errGenerateEmailCodeFailed)
	}

	if err := db.SetJSON(ctx, codeKey, code, emailCodeExpiry); err != nil {
		logger.ErrorF(ctx, "[User] Failed to store email code in Redis: %v", err)
		return badRequestError(errGenerateEmailCodeFailed)
	}
	if err := db.SetJSON(ctx, cooldownKey, "1", emailCodeCooldown); err != nil {
		logger.WarnF(ctx, "[User] Failed to set email cooldown key in Redis: %v", err)
	}

	payloadBytes, err := json.Marshal(SendEmailPayload{
		To:      email,
		Subject: emailSubject,
		Body:    emailBody,
	})
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to marshal send-email task payload: %v", err)
		return internalError(errDispatchEmailTaskFailed)
	}
	if _, err := task.DispatchTask(ctx, TaskTypeSendEmail, payloadBytes, "system"); err != nil {
		logger.ErrorF(ctx, "[User] Failed to dispatch send-email task: %v", err)
		return badRequestError(errDispatchEmailTaskFailed)
	}
	return nil
}

func verifyEmailCode(ctx context.Context, email, scene, code string) bool {
	if db.Redis == nil {
		return false
	}
	codeKey := getEmailCodeKey(scene, email)
	var storedCode string
	if err := db.GetJSON(ctx, codeKey, &storedCode); err != nil {
		return false
	}
	sumGot := sha256.Sum256([]byte(strings.TrimSpace(code)))
	sumWant := sha256.Sum256([]byte(strings.TrimSpace(storedCode)))
	if subtle.ConstantTimeCompare(sumGot[:], sumWant[:]) != 1 {
		return false
	}
	if err := db.Redis.Del(ctx, db.PrefixedKey(codeKey)).Err(); err != nil {
		logger.WarnF(ctx, "[User] Failed to delete verified email code key: %v", err)
	}
	return true
}

func processLoginEmailVerification(ctx context.Context, code string, user *identity.User) (LoginEmailVerificationResult, error) {
	if code != "" {
		if !verifyEmailCode(ctx, user.Email, "login", code) {
			return LoginEmailVerificationResult{
				Status:  LoginEmailVerificationRejected,
				Message: errEmailCodeInvalidOrExpired,
			}, nil
		}
		return LoginEmailVerificationResult{Status: LoginEmailVerificationPassed}, nil
	}

	// 如果 SMTP 未配置，或者用户没有绑定邮箱（无法发送验证码），则使用临时码 888888
	if !isSMTPConfigured(ctx) || user.Email == "" {
		if db.Redis == nil {
			logger.ErrorF(ctx, "[User] Redis client is nil for temporary login code")
			return LoginEmailVerificationResult{}, internalError(errGenerateEmailCodeFailed)
		}
		codeKey := getEmailCodeKey("login", user.Email)
		if err := db.SetJSON(ctx, codeKey, "888888", emailCodeExpiry); err != nil {
			logger.ErrorF(ctx, "[User] Failed to store temporary login code in Redis: %v", err)
			return LoginEmailVerificationResult{}, badRequestError(errGenerateEmailCodeFailed)
		}
		msg := errSMTPInvalidUseTempCodePrefix + errSMTPInvalidUseTempCode
		if isSMTPConfigured(ctx) {
			msg = errSMTPInvalidUseTempCodePrefix + errEmailNoAddressTempCode
		}
		return LoginEmailVerificationResult{
			Status:  LoginEmailVerificationRejected,
			Message: msg,
		}, nil
	}

	cooldownKey := getEmailCooldownKey("login", user.Email)
	var temp string
	if db.Redis != nil {
		if err := db.GetJSON(ctx, cooldownKey, &temp); err != nil {
			if err := sendEmailVerificationCode(ctx, user.Email, "login", "login_email"); err != nil {
				return LoginEmailVerificationResult{}, err
			}
		}
	}

	maskedEmail := pkgu.MaskEmail(user.Email)
	return LoginEmailVerificationResult{
		Status:  LoginEmailVerificationPending,
		Message: errNeedEmailCodePrefix + maskedEmail,
	}, nil
}

func authenticatePasswordLogin(ctx context.Context, clientIP string, req loginRequest) (*loginOutcome, error) {
	if !readBoolConfig(ctx, model.ConfigKeyPasswordLoginEnabled, true) {
		return nil, badRequestError(errPasswordLoginDisabled)
	}
	if loginAttemptsBlocked(ctx, clientIP) {
		return nil, badRequestError(errLoginRateLimited)
	}

	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		return nil, badRequestError(errInvalidParams)
	}

	user, err := identity.GetUserByUsernameOrEmail(ctx, req.Username)
	if err != nil {
		pkgu.DummyCheckPassword(req.Password)
		recordFailedLogin(ctx, clientIP)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "[LoginAudit] failed login lookup for input %q (IP: %s): %v", req.Username, clientIP, err)
		} else {
			logger.WarnF(ctx, "[LoginAudit] failed login attempt (username not found) for input: %s, IP: %s", req.Username, clientIP)
		}
		return nil, badRequestError(errUsernameOrPasswordWrong)
	}
	if !user.IsActive {
		recordFailedLogin(ctx, clientIP)
		logger.WarnF(ctx, "[LoginAudit] banned user login attempt for username: %s, ID: %d, IP: %s", user.Username, user.ID, clientIP)
		return nil, badRequestError(errUsernameOrPasswordWrong)
	}

	isPlaintext := !user.IsPasswordEncrypted()
	if !user.CheckPassword(req.Password) {
		recordFailedLogin(ctx, clientIP)
		logger.WarnF(ctx, "[LoginAudit] failed login attempt (incorrect password) for username: %s, ID: %d, IP: %s", user.Username, user.ID, clientIP)
		return nil, badRequestError(errUsernameOrPasswordWrong)
	}

	if readBoolConfig(ctx, model.ConfigKeyEmailLoginVerificationEnabled, false) {
		result, verifyErr := processLoginEmailVerification(ctx, req.Code, &user)
		if verifyErr != nil {
			return nil, verifyErr
		}
		if result.Status != LoginEmailVerificationPassed {
			return nil, badRequestError(result.Message)
		}
	}

	user.LastLoginAt = time.Now()
	if err := identity.UpdateUserLastLoginAt(ctx, user.ID, user.LastLoginAt); err != nil {
		logger.ErrorF(ctx, "[User] Failed to update last_login_at for user %d: %v", user.ID, err)
		return nil, badRequestError(errUpdateLastLoginFailed)
	}
	clearFailedLogins(ctx, clientIP)

	return &loginOutcome{
		User:               &user,
		NeedChangePassword: isPlaintext,
	}, nil
}

func registerPasswordUser(ctx context.Context, req registerRequest) (*identity.User, error) {
	if !readBoolConfig(ctx, model.ConfigKeyRegistrationEnabled, false) ||
		!readBoolConfig(ctx, model.ConfigKeyPasswordRegisterEnabled, false) {
		return nil, badRequestError(errRegistrationDisabled)
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Password = strings.TrimSpace(req.Password)
	req.Nickname = strings.TrimSpace(req.Nickname)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.Email = strings.TrimSpace(req.Email)
	req.Code = strings.TrimSpace(req.Code)

	if req.Username == "" || req.Password == "" {
		return nil, badRequestError(errInvalidParams)
	}
	if req.Email == "" {
		return nil, badRequestError(errEmailRequired)
	}
	if len(req.Password) < minPasswordLength {
		return nil, badRequestError(errPasswordTooShort)
	}

	if readBoolConfig(ctx, model.ConfigKeyEmailRegisterVerificationEnabled, false) {
		if req.Code == "" {
			return nil, badRequestError(errEmailOrCodeRequired)
		}
		if !verifyEmailCode(ctx, req.Email, "register", req.Code) {
			return nil, badRequestError(errEmailCodeInvalidOrExpired)
		}
	}

	nickname := req.Nickname
	if nickname == "" {
		nickname = req.DisplayName
	}
	if nickname == "" {
		nickname = req.Username
	}

	user := identity.User{
		ID:          idgen.NextUint64ID(),
		Username:    req.Username,
		Nickname:    nickname,
		Email:       req.Email,
		IsActive:    true,
		IsAdmin:     false,
		LastLoginAt: time.Now(),
	}
	if err := user.SetEncryptedPassword(req.Password); err != nil {
		logger.ErrorF(ctx, "[User] Password encryption failed during registration for %q: %v", req.Username, err)
		return nil, internalError(errPasswordEncryptFailed)
	}

	if err := identity.RegisterUserWithChecks(ctx, &user); err != nil {
		errLower := strings.ToLower(err.Error())
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(errLower, "duplicate") || strings.Contains(errLower, "unique") {
			return nil, badRequestError(errRegisterDuplicateUser)
		}
		logger.ErrorF(ctx, "[User] Registration failed for %q: %v", req.Username, err)
		return nil, badRequestError(errRegisterFailed)
	}

	return &user, nil
}

func sendUserEmailCode(ctx context.Context, req sendEmailCodeRequest) error {
	email := strings.TrimSpace(req.Email)
	if email == "" {
		return badRequestError(errEmailRequired)
	}
	if req.Scene != "register" {
		return badRequestError(errUnsupportedEmailScene)
	}

	count, err := identity.CountUsersByEmail(ctx, email)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to check existing email %q: %v", email, err)
		return internalError(errEmailCheckFailed)
	}
	if count > 0 {
		return badRequestError(errEmailAlreadyRegistered)
	}

	if db.Redis != nil {
		cooldownKey := getEmailCooldownKey("register", email)
		var temp string
		if err := db.GetJSON(ctx, cooldownKey, &temp); err == nil {
			return badRequestError(errEmailCodeCooldown)
		}
	}

	return sendEmailVerificationCode(ctx, email, "register", "register_email")
}

func isValidEmailFormat(raw string) bool {
	addr, err := netmail.ParseAddress(raw)
	if err != nil || addr.Address != raw {
		return false
	}
	_, domain, ok := strings.Cut(addr.Address, "@")
	return ok && strings.Contains(domain, ".")
}

func updateUserProfile(ctx context.Context, userID uint64, req updateProfileRequest) (*identity.User, error) {
	dbUser, err := identity.GetUserByID(ctx, userID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "[User] Failed to load user %d for profile update: %v", userID, err)
		}
		return nil, badRequestError(errUserNotFound)
	}

	email := strings.TrimSpace(req.Email)
	if email != "" && email != dbUser.Email {
		if !isValidEmailFormat(email) {
			return nil, badRequestError(errEmailFormatInvalid)
		}

		count, err := identity.CountUsersByEmailExceptID(ctx, email, dbUser.ID)
		if err != nil {
			logger.ErrorF(ctx, "[User] Failed to check duplicate email for user %d: %v", dbUser.ID, err)
			return nil, internalError(errEmailCheckFailed)
		}
		if count > 0 {
			return nil, badRequestError(errEmailAlreadyBound)
		}
	}

	dbUser.Nickname = strings.TrimSpace(req.Nickname)
	if dbUser.Nickname == "" {
		dbUser.Nickname = dbUser.Username
	}
	dbUser.Email = email
	dbUser.AvatarURL = req.AvatarURL
	dbUser.Bio = req.Bio
	dbUser.Phone = strings.TrimSpace(req.Phone)
	dbUser.Gender = strings.TrimSpace(req.Gender)
	dbUser.Website = strings.TrimSpace(req.Website)
	dbUser.Location = strings.TrimSpace(req.Location)

	if err := identity.UpdateUser(ctx, &dbUser); err != nil {
		logger.ErrorF(ctx, "[User] Failed to update user %d profile: %v", dbUser.ID, err)
		return nil, internalError(errUpdateProfileFailed)
	}
	return &dbUser, nil
}

// ResetPasswordByUsername updates a user's password and revokes existing access tokens.
func ResetPasswordByUsername(ctx context.Context, username, newPass string) (identity.User, error) {
	dbUser, err := identity.GetUserByUsername(ctx, username)
	if err != nil {
		return identity.User{}, err
	}
	if err := applyNewPasswordAndRevokeTokens(ctx, &dbUser, newPass); err != nil {
		return identity.User{}, err
	}
	return dbUser, nil
}

func changePasswordLogic(ctx context.Context, userID uint64, req changePasswordRequest) error {
	oldPass := strings.TrimSpace(req.OldPassword)
	newPass := strings.TrimSpace(req.NewPassword)
	if oldPass == "" || newPass == "" {
		return badRequestError(errInvalidParams)
	}
	if len(newPass) < minPasswordLength {
		return badRequestError(errNewPasswordTooShort)
	}

	dbUser, err := identity.GetUserByID(ctx, userID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "[User] Failed to load user %d for password change: %v", userID, err)
		}
		return badRequestError(errUserNotFound)
	}

	if !dbUser.CheckPassword(oldPass) {
		return badRequestError(errOldPasswordIncorrect)
	}

	if err := applyNewPasswordAndRevokeTokens(ctx, &dbUser, newPass); err != nil {
		return err
	}
	return nil
}

func applyNewPasswordAndRevokeTokens(ctx context.Context, dbUser *identity.User, newPass string) error {
	if err := dbUser.SetEncryptedPassword(newPass); err != nil {
		logger.ErrorF(ctx, "[User] Failed to encrypt new password for user %d: %v", dbUser.ID, err)
		return internalError(errPasswordEncryptFailed)
	}
	tokenHashes, err := identity.UpdateUserPasswordAndRevokeTokens(ctx, dbUser.ID, dbUser.Password)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to update password and revoke tokens for user %d: %v", dbUser.ID, err)
		return badRequestError(errUpdatePasswordFailed)
	}
	for _, hash := range tokenHashes {
		oauth.InvalidateCachedToken(ctx, hash)
	}
	oauth.InvalidateCachedUser(ctx, dbUser.ID)
	return nil
}

func listAccessTokensLogic(ctx context.Context, userID uint64) ([]identity.AccessToken, error) {
	tokens, err := identity.ListAccessTokensByUserID(ctx, userID)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to list access tokens for user %d: %v", userID, err)
		return nil, internalError(errListTokensFailed)
	}
	return tokens, nil
}

func createUserAccessToken(ctx context.Context, user *identity.User, req createTokenRequest) (*tokenResponse, error) {
	if user == nil {
		return nil, unauthorizedError(errLoginRequired)
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return nil, badRequestError(errTokenNameRequired)
	}
	if req.IsAdmin && !user.IsAdmin {
		return nil, badRequestError(errAdminTokenRequiresAdmin)
	}

	maxLimit := defaultMaxAPIKeys
	if val, err := settings.GetIntByKey(ctx, model.ConfigKeyMaxAPIKeysPerUser); err == nil {
		maxLimit = val
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[User] Failed to read %s, using default=%d: %v", model.ConfigKeyMaxAPIKeysPerUser, defaultMaxAPIKeys, err)
	}

	count, err := identity.CountAccessTokensByUserID(ctx, user.ID)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to count access tokens for user %d: %v", user.ID, err)
		return nil, internalError(errCountTokensFailed)
	}
	if int(count) >= maxLimit {
		return nil, badRequestError(errAccessTokenLimitReached)
	}

	tokenStr, err := identity.GenerateTokenString()
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to generate access token string for user %d: %v", user.ID, err)
		return nil, internalError(errGenerateTokenFailed)
	}

	tokenRecord := identity.AccessToken{
		UserID:      user.ID,
		Name:        req.Name,
		TokenHash:   identity.HashToken(tokenStr),
		MaskedToken: identity.MaskTokenString(tokenStr),
		IsAdmin:     req.IsAdmin,
	}
	if err := identity.CreateAccessToken(ctx, &tokenRecord); err != nil {
		logger.ErrorF(ctx, "[User] Failed to create access token for user %d: %v", user.ID, err)
		return nil, internalError(errCreateTokenFailed)
	}
	oauth.SetCachedToken(ctx, tokenRecord.TokenHash, &tokenRecord)

	return &tokenResponse{
		Token:  tokenStr,
		Record: tokenRecord,
	}, nil
}

func deleteAccessTokenLogic(ctx context.Context, id, userID uint64) error {
	tokenRecord, err := identity.GetAccessTokenByIDAndUserID(ctx, id, userID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "[User] Failed to load access token %d for user %d: %v", id, userID, err)
		}
		return badRequestError(errTokenNotFoundOrForbidden)
	}
	oauth.InvalidateCachedToken(ctx, tokenRecord.TokenHash)

	rows, err := identity.DeleteAccessTokenForUser(ctx, id, userID)
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to delete access token %d for user %d: %v", id, userID, err)
		return internalError(errDeleteTokenFailed)
	}
	if rows == 0 {
		return badRequestError(errTokenNotFoundOrForbidden)
	}
	return nil
}

func rotateAccessTokenLogic(ctx context.Context, id, userID uint64) (*tokenResponse, error) {
	tokenRecord, err := identity.GetAccessTokenByIDAndUserID(ctx, id, userID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.ErrorF(ctx, "[User] Failed to load access token %d for rotation (user=%d): %v", id, userID, err)
		}
		return nil, badRequestError(errTokenNotFoundOrForbidden)
	}

	oauth.InvalidateCachedToken(ctx, tokenRecord.TokenHash)

	newTokenStr, err := identity.GenerateTokenString()
	if err != nil {
		logger.ErrorF(ctx, "[User] Failed to generate rotated token string for user %d: %v", userID, err)
		return nil, internalError(errGenerateTokenFailed)
	}

	tokenRecord.TokenHash = identity.HashToken(newTokenStr)
	tokenRecord.MaskedToken = identity.MaskTokenString(newTokenStr)

	if err := identity.SaveAccessToken(ctx, &tokenRecord); err != nil {
		logger.ErrorF(ctx, "[User] Failed to save rotated access token %d for user %d: %v", id, userID, err)
		return nil, internalError(errRotateTokenFailed)
	}

	oauth.SetCachedToken(ctx, tokenRecord.TokenHash, &tokenRecord)

	return &tokenResponse{
		Token:  newTokenStr,
		Record: tokenRecord,
	}, nil
}

// SystemUserID returns the platform identity used for managed artifacts.
func SystemUserID(ctx context.Context) uint64 {
	return identity.GetSystemUser(ctx).ID
}
