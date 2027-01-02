// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const swDirPrefix = "sw/"

const defaultSWOfflineTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>Offline | OpenFlare</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body {
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
      background-color: #ffffff;
      color: #333333;
      min-height: 100vh;
      display: flex;
      flex-direction: column;
      justify-content: center;
      align-items: center;
      text-align: center;
      padding: 48px 24px;
      -webkit-font-smoothing: antialiased;
    }
    .container {
      max-width: 600px;
      width: 100%;
      display: flex;
      flex-direction: column;
      align-items: center;
      gap: 24px;
    }
    .status-title {
      font-size: 48px;
      font-weight: 700;
      color: #333333;
      line-height: 1.2;
      letter-spacing: -0.02em;
    }
    .description {
      font-size: 18px;
      line-height: 1.6;
      color: #666666;
      max-width: 480px;
    }
    .details {
      width: 100%;
      max-width: 460px;
      border-top: 1px dashed #e5e5e5;
      border-bottom: 1px dashed #e5e5e5;
      padding: 16px 0;
      display: grid;
      grid-template-columns: auto 1fr;
      gap: 10px 16px;
      text-align: left;
      font-size: 13px;
      line-height: 1.5;
    }
    .details dt {
      color: #888888;
      white-space: nowrap;
    }
    .details dd {
      color: #333333;
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      word-break: break-all;
      text-align: right;
    }
    .footer {
      margin-top: 32px;
      display: flex;
      align-items: center;
      justify-content: center;
      gap: 8px;
      color: #999999;
      font-size: 14px;
      font-weight: 500;
    }
    .brand-icon { color: #000; display: block; width: 20px; height: 20px; }
    @media (max-width: 480px) {
      .status-title { font-size: 36px; }
      .description { font-size: 16px; }
      .details { grid-template-columns: 1fr; gap: 2px; }
      .details dd { text-align: left; margin-bottom: 8px; }
    }
  </style>
</head>
<body>
<div class="container">
  <h1 class="status-title">Offline</h1>
  <p class="description">
    This domain is temporarily unreachable. Contact the website administrator through another channel for the latest access address.
  </p>
  <dl class="details">
    <dt>Status</dt>
    <dd>Temporarily unreachable</dd>
    <dt>Recovery</dt>
    <dd>Retry later</dd>
  </dl>
  <div class="footer">
    <!-- openflare-brand -->
    <span>OpenFlare</span>
  </div>
</div>
</body>
</html>
`

// DefaultSWOfflineHTML is the built-in contact page shown when the domain is blocked.
var DefaultSWOfflineHTML = withBrandMark(defaultSWOfflineTemplate)

// EffectiveSWOfflineHTML returns custom HTML when set, otherwise the built-in default.
func EffectiveSWOfflineHTML(cfg ConfigSnapshot) string {
	if strings.TrimSpace(cfg.SWOfflineHTML) == "" {
		return DefaultSWOfflineHTML
	}
	return cfg.SWOfflineHTML
}

// ServiceWorkerSupportFiles returns the sw.js script and offline contact page.
// The sw.js content is derived from the offline HTML (see defaultSWJS) so that
// HTML-only edits change the script, forcing browsers to re-install the worker
// and re-cache the updated page.
func ServiceWorkerSupportFiles(cfg ConfigSnapshot) []SupportFile {
	if !cfg.SWOfflineEnabled {
		return nil
	}
	html := EffectiveSWOfflineHTML(cfg)
	return []SupportFile{
		{Path: swDirPrefix + "sw.js", Content: defaultSWJS(html)},
		{Path: swDirPrefix + "offline.html", Content: html},
	}
}

// swJSTemplate is the service worker body. The cache name is replaced with a
// version derived from the offline HTML: editing the HTML changes the cache
// name, which changes the sw.js bytes, which makes the browser re-install the
// worker (sw.js is served with Cache-Control: no-cache) and fetch the new
// /offline.html into the fresh cache during install.
const swJSTemplate = `var CACHE = "__CACHE_NAME__";
var OFFLINE = "/offline.html";
self.addEventListener("install", function (e) {
  e.waitUntil(caches.open(CACHE).then(function (c) { return c.addAll([OFFLINE]); }));
  self.skipWaiting();
});
self.addEventListener("activate", function (e) {
  e.waitUntil(caches.keys().then(function (keys) {
    return Promise.all(keys.filter(function (k) { return k.indexOf("openflare-offline-") === 0 && k !== CACHE; }).map(function (k) { return caches.delete(k); }));
  }));
  self.clients.claim();
});
self.addEventListener("fetch", function (e) {
  if (e.request.method !== "GET" || e.request.mode !== "navigate") { return; }
  e.respondWith(
    fetch(e.request).catch(function () {
      return caches.match(e.request).then(function (r) { return r || caches.match(OFFLINE); });
    })
  );
});
`

func defaultSWJS(offlineHTML string) string {
	sum := sha256.Sum256([]byte(offlineHTML))
	version := hex.EncodeToString(sum[:])[:12]
	return strings.ReplaceAll(swJSTemplate, "__CACHE_NAME__", "openflare-offline-"+version)
}
