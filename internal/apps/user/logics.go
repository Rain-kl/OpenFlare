// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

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
	"strings"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/oauth"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/infra/task"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
	pkgu "github.com/Rain-kl/Wavelet/pkg/util"
)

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

type updateProfileInput struct {
	Nickname  string
	Email     string
	AvatarURL string
	Bio       string
	Phone     string
	Gender    string
	Website   string
	Location  string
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
		return
	}
	if n == 1 {
		_ = db.Redis.Expire(ctx, key, loginFailLimitWindow).Err()
	}
}

func clearFailedLogins(ctx context.Context, ip string) {
	if db.Redis == nil {
		return
	}
	_ = db.Redis.Del(ctx, db.PrefixedKey(loginFailLimitKey(ip))).Err()
}
func isPasswordLoginEnabled(ctx context.Context) bool {
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeyPasswordLoginEnabled)
	if err != nil {
		return true
	}
	return enabled
}

func isPasswordRegisterEnabled(ctx context.Context) bool {
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeyPasswordRegisterEnabled)
	if err != nil {
		return false
	}
	return enabled
}

func isRegistrationEnabled(ctx context.Context) bool {
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeyRegistrationEnabled)
	if err != nil {
		return false
	}
	return enabled
}

func isEmailLoginVerificationEnabled(ctx context.Context) bool {
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeyEmailLoginVerificationEnabled)
	if err != nil {
		return false
	}
	return enabled
}

func isEmailRegisterVerificationEnabled(ctx context.Context) bool {
	enabled, err := repository.GetBoolByKey(ctx, model.ConfigKeyEmailRegisterVerificationEnabled)
	if err != nil {
		return false
	}
	return enabled
}

func isSMTPConfigured(ctx context.Context) bool {
	scHost, errHost := repository.GetSystemConfigByKey(ctx, model.ConfigKeySMTPHost)
	scPort, errPort := repository.GetSystemConfigByKey(ctx, model.ConfigKeySMTPPort)
	scUser, errUser := repository.GetSystemConfigByKey(ctx, model.ConfigKeySMTPUsername)
	scPass, errPass := repository.GetSystemConfigByKey(ctx, model.ConfigKeySMTPPassword)
	if errHost != nil || errPort != nil || errUser != nil || errPass != nil {
		return false
	}
	return scHost.Value != "" && scPort.Value != "" && scUser.Value != "" && scPass.Value != ""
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
		return errors.New(errSMTPConfigIncomplete)
	}

	code, err := generateVerificationCode()
	if err != nil {
		return errors.New(errGenerateEmailCodeFailed)
	}
	codeKey := getEmailCodeKey(scene, email)
	cooldownKey := getEmailCooldownKey(scene, email)

	tmpl, err := repository.GetTemplateByKey(ctx, templateName)
	if err != nil {
		return fmt.Errorf("template %s was not found or is unavailable: %w", templateName, err)
	}
	emailSubject, emailBody, err := tmpl.Render(map[string]any{"Code": code})
	if err != nil {
		return fmt.Errorf(errRenderEmailTemplateFailed, err)
	}

	if err := db.SetJSON(ctx, codeKey, code, emailCodeExpiry); err != nil {
		return errors.New(errGenerateEmailCodeFailed)
	}
	_ = db.SetJSON(ctx, cooldownKey, "1", emailCodeCooldown)

	payload := SendEmailPayload{
		To:      email,
		Subject: emailSubject,
		Body:    emailBody,
	}
	payloadBytes, _ := json.Marshal(payload)
	_, err = task.DispatchTask(ctx, TaskTypeSendEmail, payloadBytes, "system")
	if err != nil {
		return errors.New(errDispatchEmailTaskFailed)
	}
	return nil
}

func verifyEmailCode(ctx context.Context, email, scene, code string) bool {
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
	_ = db.Redis.Del(ctx, db.PrefixedKey(codeKey)).Err()
	return true
}

func processLoginEmailVerification(ctx context.Context, code string, user *model.User) (LoginEmailVerificationResult, error) {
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
		codeKey := getEmailCodeKey("login", user.Email)
		if err := db.SetJSON(ctx, codeKey, "888888", emailCodeExpiry); err != nil {
			return LoginEmailVerificationResult{}, errors.New(errGenerateEmailCodeFailed)
		}
		var msg string
		if !isSMTPConfigured(ctx) {
			msg = errSMTPInvalidUseTempCodePrefix + errSMTPInvalidUseTempCode
		} else {
			msg = errSMTPInvalidUseTempCodePrefix + "This account has no email address; use a temporary code to sign in"
		}
		return LoginEmailVerificationResult{
			Status:  LoginEmailVerificationRejected,
			Message: msg,
		}, nil
	}

	cooldownKey := getEmailCooldownKey("login", user.Email)
	var temp string
	if err := db.GetJSON(ctx, cooldownKey, &temp); err != nil {
		if err := sendEmailVerificationCode(ctx, user.Email, "login", "login_email"); err != nil {
			return LoginEmailVerificationResult{}, err
		}
	}

	maskedEmail := pkgu.MaskEmail(user.Email)
	return LoginEmailVerificationResult{
		Status:  LoginEmailVerificationPending,
		Message: errNeedEmailCodePrefix + maskedEmail,
	}, nil
}

func sendRegisterEmailCode(ctx context.Context, email string) error {
	email = strings.TrimSpace(email)
	if email == "" {
		return errors.New(errEmailRequired)
	}

	count, err := repository.CountUsersByEmail(ctx, email)
	if err != nil {
		return err
	}
	if count > 0 {
		return errors.New(errEmailAlreadyRegistered)
	}

	cooldownKey := getEmailCooldownKey("register", email)
	var temp string
	if err := db.GetJSON(ctx, cooldownKey, &temp); err == nil {
		return errors.New(errEmailCodeCooldown)
	}

	return sendEmailVerificationCode(ctx, email, "register", "register_email")
}

func validateRegisterEmailVerification(ctx context.Context, email, code string) error {
	if !isEmailRegisterVerificationEnabled(ctx) {
		return nil
	}
	if email == "" || code == "" {
		return errors.New(errEmailOrCodeRequired)
	}
	if !verifyEmailCode(ctx, email, "register", code) {
		return errors.New(errEmailCodeInvalidOrExpired)
	}
	return nil
}

func updateUserProfile(ctx context.Context, userID uint64, input updateProfileInput) (*model.User, error) {
	dbUser, err := repository.GetUserByID(ctx, userID)
	if err != nil {
		return nil, errors.New(errUserNotFound)
	}

	input.Email = strings.TrimSpace(input.Email)
	if input.Email != "" && input.Email != dbUser.Email {
		if !strings.Contains(input.Email, "@") || !strings.Contains(input.Email, ".") {
			return nil, errors.New(errEmailFormatInvalid)
		}

		count, err := repository.CountUsersByEmailExceptID(ctx, input.Email, dbUser.ID)
		if err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, errors.New(errEmailAlreadyBound)
		}
	}

	dbUser.Nickname = strings.TrimSpace(input.Nickname)
	if dbUser.Nickname == "" {
		dbUser.Nickname = dbUser.Username
	}
	dbUser.Email = input.Email
	dbUser.AvatarURL = input.AvatarURL
	dbUser.Bio = input.Bio
	dbUser.Phone = strings.TrimSpace(input.Phone)
	dbUser.Gender = strings.TrimSpace(input.Gender)
	dbUser.Website = strings.TrimSpace(input.Website)
	dbUser.Location = strings.TrimSpace(input.Location)

	if err := repository.UpdateUser(ctx, &dbUser); err != nil {
		return nil, err
	}
	return &dbUser, nil
}

func getUserByUsernameOrEmail(ctx context.Context, input string) (*model.User, error) {
	user, err := repository.GetUserByUsernameOrEmail(ctx, input)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func updateLastLogin(ctx context.Context, user *model.User) error {
	return repository.UpdateUserLastLoginAt(ctx, user.ID, user.LastLoginAt)
}

func registerUserLogic(ctx context.Context, u *model.User) error {
	if err := repository.RegisterUserWithChecks(ctx, u); err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "UNIQUE") {
			return errors.New("username or email address is already in use")
		}
		return errors.New("registration failed; please try again later")
	}
	return nil
}

// ResetPasswordByUsername updates a user's password and revokes existing access tokens.
func ResetPasswordByUsername(ctx context.Context, username, newPass string) (model.User, error) {
	dbUser, err := repository.GetUserByUsername(ctx, username)
	if err != nil {
		return model.User{}, err
	}
	if err := applyNewPasswordAndRevokeTokens(ctx, &dbUser, newPass); err != nil {
		return model.User{}, err
	}
	return dbUser, nil
}

func changePasswordLogic(ctx context.Context, userID uint64, oldPass, newPass string) error {
	dbUser, err := repository.GetUserByID(ctx, userID)
	if err != nil {
		return errors.New(errUserNotFound)
	}

	if !dbUser.CheckPassword(oldPass) {
		return errors.New(errOldPasswordIncorrect)
	}

	if err := dbUser.SetEncryptedPassword(newPass); err != nil {
		return errors.New(errPasswordEncryptFailed)
	}

	if err := revokeAndSavePassword(ctx, &dbUser); err != nil {
		return errors.New("failed to update password; please try again later")
	}
	return nil
}

func applyNewPasswordAndRevokeTokens(ctx context.Context, dbUser *model.User, newPass string) error {
	if err := dbUser.SetEncryptedPassword(newPass); err != nil {
		return errors.New(errPasswordEncryptFailed)
	}
	return revokeAndSavePassword(ctx, dbUser)
}

func revokeAndSavePassword(ctx context.Context, dbUser *model.User) error {
	tokenHashes, err := repository.UpdateUserPasswordAndRevokeTokens(ctx, dbUser.ID, dbUser.Password)
	if err != nil {
		return fmt.Errorf("failed to update password and revoke access tokens: %w", err)
	}
	for _, hash := range tokenHashes {
		oauth.InvalidateCachedToken(ctx, hash)
	}
	oauth.InvalidateCachedUser(ctx, dbUser.ID)
	return nil
}

func listAccessTokensLogic(ctx context.Context, userID uint64) ([]model.AccessToken, error) {
	tokens, err := repository.ListAccessTokensByUserID(ctx, userID)
	if err != nil {
		return nil, errors.New("failed to get token list; please try again later")
	}
	return tokens, nil
}

func countAccessTokensLogic(ctx context.Context, userID uint64) (int64, error) {
	count, err := repository.CountAccessTokensByUserID(ctx, userID)
	if err != nil {
		return 0, errors.New("failed to count tokens; please try again later")
	}
	return count, nil
}

func createAccessTokenLogic(ctx context.Context, record *model.AccessToken) error {
	if err := repository.CreateAccessToken(ctx, record); err != nil {
		return errors.New("failed to create token; please try again later")
	}
	oauth.SetCachedToken(ctx, record.TokenHash, record)
	return nil
}

func deleteAccessTokenLogic(ctx context.Context, id, userID uint64) error {
	tokenRecord, err := repository.GetAccessTokenByIDAndUserID(ctx, id, userID)
	if err != nil {
		return errors.New(errTokenNotFoundOrForbidden)
	}
	oauth.InvalidateCachedToken(ctx, tokenRecord.TokenHash)

	rows, err := repository.DeleteAccessTokenForUser(ctx, id, userID)
	if err != nil {
		return errors.New("failed to delete token; please try again later")
	}
	if rows == 0 {
		return errors.New(errTokenNotFoundOrForbidden)
	}
	return nil
}

func rotateAccessTokenLogic(ctx context.Context, id, userID uint64) (string, *model.AccessToken, error) {
	tokenRecord, err := repository.GetAccessTokenByIDAndUserID(ctx, id, userID)
	if err != nil {
		return "", nil, errors.New(errTokenNotFoundOrForbidden)
	}

	oauth.InvalidateCachedToken(ctx, tokenRecord.TokenHash)

	newTokenStr, err := model.GenerateTokenString()
	if err != nil {
		return "", nil, errors.New(errGenerateTokenFailed)
	}

	newTokenHash := model.HashToken(newTokenStr)
	newMaskedToken := model.MaskTokenString(newTokenStr)

	tokenRecord.TokenHash = newTokenHash
	tokenRecord.MaskedToken = newMaskedToken

	if err := repository.SaveAccessToken(ctx, &tokenRecord); err != nil {
		return "", nil, errors.New("failed to rotate token; please try again later")
	}

	oauth.SetCachedToken(ctx, tokenRecord.TokenHash, &tokenRecord)

	return newTokenStr, &tokenRecord, nil
}
