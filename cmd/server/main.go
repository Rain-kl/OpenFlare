// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package main 是 OpenFlare 平台的程序入口
package main

import "github.com/Rain-kl/OpenFlare/cmd/server/cli"

// @title OpenFlare API
// @version 1.0.0
// @description OpenFlare 平台后端 API，提供用户认证、系统配置、任务调度与边缘节点管理能力。
// @contact.name OpenFlare
// @contact.url https://github.com/Rain-kl/OpenFlare
// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html
// @BasePath /
// @securityDefinitions.apikey SessionCookie
// @in cookie
// @name session
// @securityDefinitions.apikey AgentTokenAuth
// @in header
// @name X-Agent-Token
// @securityDefinitions.apikey AccessTokenAuth
// @in header
// @name X-Access-Token
// @securityDefinitions.apikey AutomationBearer
// @in header
// @name Authorization
// @description OAuth access token for the OpenFlare automation API. Use the Bearer scheme.
func main() {
	cli.Execute()
}
