//go:build embed_frontend

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package root

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

//go:embed all:dist
var frontendFS embed.FS

func serveFileDirect(c *gin.Context, subFS fs.FS, filePath string) bool {
	file, err := subFS.Open(filePath)
	if err != nil {
		return false
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil || stat.IsDir() {
		return false
	}

	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		return false
	}

	// 使用 http.ServeContent 直接输出文件内容，不进行路径规范化重定向
	http.ServeContent(c.Writer, c.Request, filePath, stat.ModTime(), seeker)
	return true
}

func isBackendPath(path string) bool {
	if strings.HasPrefix(path, "/f/") {
		return true
	}
	apiPrefix := strings.TrimRight(config.Config.App.APIPrefix, "/")
	if apiPrefix == "" {
		return strings.HasPrefix(path, "/api/")
	}
	return path == apiPrefix || strings.HasPrefix(path, apiPrefix+"/")
}

func init() {
	RegisterFrontend = func(r *gin.Engine) {
		subFS, err := fs.Sub(frontendFS, "dist")
		if err != nil {
			panic(err)
		}

		r.NoRoute(func(c *gin.Context) {
			path := c.Request.URL.Path

			// API 接口路由或文件服务路由 -> 直接返回，由 Gin 处理标准 404
			if isBackendPath(path) {
				return
			}

			// 只处理 GET 和 HEAD 请求
			if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
				response.AbortWithError(c, http.StatusMethodNotAllowed, "Method not allowed")
				return
			}

			// 移除开头的斜杠以在嵌入文件系统中查找
			cleanPath := strings.TrimPrefix(path, "/")

			// 1. 根路径 -> 直接输出 index.html
			if cleanPath == "" {
				if serveFileDirect(c, subFS, "index.html") {
					return
				}
			}

			// 2. 精确匹配（如果对应的文件存在，直接输出）
			if serveFileDirect(c, subFS, cleanPath) {
				return
			}

			// 3. 目录同名 .html 及 Next.js Clean URLs 兜底逻辑
			if cleanPath != "" && serveFileDirect(c, subFS, cleanPath+".html") {
				return
			}
			if !strings.Contains(cleanPath, ".") {
				if serveFileDirect(c, subFS, cleanPath+"/index.html") {
					return
				}
			}

			// 4. Next.js static export dynamic route fallback. Runtime IDs cannot be
			// enumerated at build time, so serve the generated route shell instead of
			// falling back to the dashboard index.html.
			if fallbackPath, ok := resolveNextExportDynamicFallback(subFS, cleanPath); ok {
				if serveFileDirect(c, subFS, fallbackPath) {
					return
				}
			}

			// 5. 单页应用（SPA）前端路由兜底：返回 index.html
			if serveFileDirect(c, subFS, "index.html") {
				return
			}
		})
	}
}
