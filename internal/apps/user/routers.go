// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package user

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// Login 用户密码登录
// @Summary 用户密码登录
// @Description 使用用户名和密码登录，登录成功后建立 Session。若管理员已关闭密码登录功能则返回错误。
// @Tags user
// @Accept json
// @Produce json
// @Param request body user.loginRequest true "登录请求参数"
// @Success 200 {object} response.Any{data=oauth.BasicUserInfo} "登录成功，返回用户信息"
// @Failure 400 {object} response.Any "用户名或密码错误"
// @Failure 500 {object} response.Any "服务内部错误"
// @Router /api/v1/user/login [post]
func Login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	ctx := c.Request.Context()
	outcome, err := authenticatePasswordLogin(ctx, c.ClientIP(), req)
	if err != nil {
		abortUserError(c, err)
		return
	}

	var extras map[string]any
	if outcome.NeedChangePassword {
		extras = map[string]any{"need_change_password": true}
	}
	if err := oauth.SetLoginSession(ctx, c, outcome.User, extras); err != nil {
		logger.ErrorF(ctx, "[User] Failed to persist login session for user %d: %v", outcome.User.ID, err)
		response.AbortInternal(c, errSaveSessionFailed)
		return
	}

	oauth.SetCachedUser(ctx, outcome.User.ID, outcome.User)
	logger.InfoF(ctx, "[LoginAudit] successful login for user: %s, ID: %d, IP: %s", outcome.User.Username, outcome.User.ID, c.ClientIP())
	listener.EmitAdminLoggedIn(ctx, identity.AdminRef(outcome.User), c.ClientIP())

	c.JSON(http.StatusOK, response.OK(oauth.BuildBasicUserInfo(outcome.User, outcome.NeedChangePassword)))
}

// Register 用户注册
// @Summary 用户注册
// @Description 使用用户名和密码注册新账号，注册成功后自动登录并建立 Session。密码长度不能少于 8 位。
// @Tags user
// @Accept json
// @Produce json
// @Param request body user.registerRequest true "注册请求参数"
// @Success 200 {object} response.Any{data=oauth.BasicUserInfo} "注册并登录成功，返回用户信息"
// @Failure 400 {object} response.Any "参数错误、用户名已存在或注册已关闭"
// @Failure 500 {object} response.Any "服务内部错误"
// @Router /api/v1/user/register [post]
func Register(c *gin.Context) {
	var req registerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	ctx := c.Request.Context()
	registeredUser, err := registerPasswordUser(ctx, req)
	if err != nil {
		abortUserError(c, err)
		return
	}

	if err := oauth.SetLoginSession(ctx, c, registeredUser); err != nil {
		logger.ErrorF(ctx, "[User] Failed to persist login session after registration for user %d: %v", registeredUser.ID, err)
		response.AbortInternal(c, errSaveSessionFailed)
		return
	}

	c.JSON(http.StatusOK, response.OK(oauth.BuildBasicUserInfo(registeredUser, false)))
}

// Logout 用户退出登录
// @Summary 用户退出登录
// @Description 清除用户登录 Session，完成退出
// @Tags user
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=string} "退出成功"
// @Failure 500 {object} response.Any "Session 清除失败"
// @Router /api/v1/user/logout [get]
func Logout(c *gin.Context) {
	ctx := c.Request.Context()
	if err := oauth.ClearLoginSession(ctx, c); err != nil {
		logger.ErrorF(ctx, "[User] Failed to clear session on logout: %v", err)
		response.AbortInternal(c, errSaveSessionFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(""))
}

// ChangePassword 修改用户密码
// @Summary 修改用户密码
// @Description 修改当前登录用户的密码。修改成功后，如果是首次明文登录的升级提示，则清除修改密码的提示状态。
// @Tags user
// @Accept json
// @Produce json
// @Param request body user.changePasswordRequest true "修改密码请求参数"
// @Success 200 {object} response.Any{data=string} "修改密码成功"
// @Failure 400 {object} response.Any "原密码错误或新密码不符合要求"
// @Failure 401 {object} response.Any "请先登录"
// @Router /api/v1/user/change-password [post]
func ChangePassword(c *gin.Context) {
	var req changePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	userObj, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if userObj == nil {
		response.AbortUnauthorized(c, errLoginRequired)
		return
	}

	ctx := c.Request.Context()
	if err := changePasswordLogic(ctx, userObj.ID, req); err != nil {
		abortUserError(c, err)
		return
	}

	// 销毁当前活跃会话以强制重新登录
	session := sessions.Default(c)
	session.Clear()
	if err := session.Save(); err != nil {
		logger.WarnF(ctx, "[User] Failed to clear current session after password change (user=%d): %v", userObj.ID, err)
	}

	c.JSON(http.StatusOK, response.OK("Password changed successfully"))
}

// SendEmailCode 发送邮箱验证码
// @Summary 发送邮箱验证码
// @Description 向指定邮箱发送验证码（用于注册场景）
// @Tags user
// @Accept json
// @Produce json
// @Param request body user.sendEmailCodeRequest true "发送验证码请求参数"
// @Success 200 {object} response.Any "发送成功"
// @Failure 400 {object} response.Any "参数错误"
// @Router /api/v1/user/send-email-code [post]
func SendEmailCode(c *gin.Context) {
	var req sendEmailCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	if err := sendUserEmailCode(c.Request.Context(), req); err != nil {
		abortUserError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// UpdateProfile 修改当前登录用户的个人资料
// @Summary 修改当前登录用户的个人资料
// @Description 修改当前登录用户的昵称、邮箱、头像、简介、电话、性别、个人网站和所在地。
// @Tags user
// @Accept json
// @Produce json
// @Param request body user.updateProfileRequest true "更新请求参数"
// @Success 200 {object} response.Any{data=oauth.BasicUserInfo} "修改成功，返回更新后的用户信息"
// @Failure 400 {object} response.Any "邮箱已被占用或参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Router /api/v1/user/profile [put]
func UpdateProfile(c *gin.Context) {
	var req updateProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}

	userObj, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if userObj == nil {
		response.AbortUnauthorized(c, errLoginRequired)
		return
	}

	ctx := c.Request.Context()
	dbUser, err := updateUserProfile(ctx, userObj.ID, req)
	if err != nil {
		abortUserError(c, err)
		return
	}
	oauth.InvalidateCachedUser(ctx, userObj.ID)

	session := sessions.Default(c)
	needChange := session.Get("need_change_password") == true

	c.JSON(http.StatusOK, response.OK(oauth.BuildBasicUserInfo(dbUser, needChange)))
}
