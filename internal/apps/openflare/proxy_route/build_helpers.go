// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package proxy_route provides helpers for building proxy route configurations.
package proxy_route

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

const (
	maxSiteAuthCredentialBytes = 255
	maxSiteAuthTTLHours        = 720
	siteAuthKeyBytes           = 32
)

type proxyRouteJSONFields struct {
	cacheRulesJSON    string
	upstreamsJSON     string
	customHeadersJSON string
}

type resolvedRouteFields struct {
	siteName           string
	originID           *uint
	upstreams          []string
	originHost         string
	cachePolicy        string
	limitConnPerServer int
	limitConnPerIP     int
	limitRate          string
	limitReqPerIP      string
	upstreamType       string
	jsonFields         *proxyRouteJSONFields
}

func resolveProxyRouteUpstreams(ctx context.Context, upstreamType string, input Input) (string, *uint, []string, error) {
	switch upstreamType {
	case edgeconfig.UpstreamTypeCompute:
		if err := validateComputeRouteInput(ctx, input.ComputeProjectID); err != nil {
			return "", nil, nil, err
		}
		return "", nil, []string{}, nil
	case edgeconfig.UpstreamTypeTunnel, edgeconfig.UpstreamTypePages:
		if upstreamType == edgeconfig.UpstreamTypePages {
			if err := validatePagesRouteInput(ctx, input.PagesProjectID); err != nil {
				return "", nil, nil, err
			}
		}
		originURL := "http://127.0.0.1"
		return originURL, nil, []string{originURL}, nil
	default:
		originURL, originID, err := resolveProxyRoutePrimaryOrigin(ctx, input)
		if err != nil {
			return "", nil, nil, err
		}
		upstreams, err := normalizeUpstreams(originURL, input.Upstreams)
		if err != nil {
			return "", nil, nil, err
		}
		return originURL, originID, upstreams, nil
	}
}

func marshalProxyRouteJSONFields(
	upstreams []string,
	cacheRules []string,
	customHeaders []CustomHeaderInput,
) (*proxyRouteJSONFields, error) {
	cacheRulesJSON, err := json.Marshal(cacheRules)
	if err != nil {
		return nil, err
	}
	upstreamsJSON, err := json.Marshal(upstreams)
	if err != nil {
		return nil, err
	}
	customHeadersJSON, err := json.Marshal(customHeaders)
	if err != nil {
		return nil, err
	}
	return &proxyRouteJSONFields{
		cacheRulesJSON:    string(cacheRulesJSON),
		upstreamsJSON:     string(upstreamsJSON),
		customHeadersJSON: string(customHeadersJSON),
	}, nil
}

func applyProxyRouteAuth(ctx context.Context, route *cpsite.ProxyRoute, input *Input) error {
	if input.SiteOIDC == nil && route.SiteOIDCSourceID != 0 {
		// Missing or null is not consent to remove or replace an existing policy.
		stored, err := decodeStoredSiteOIDC(route)
		if err != nil {
			return err
		}
		input.SiteOIDC = stored
	} else if input.SiteOIDC != nil && input.SiteOIDC.SourceID == 0 {
		if len(input.SiteOIDC.Subjects) != 0 || len(input.SiteOIDC.Emails) != 0 {
			return badRequestError(errProxyRouteOIDCSource)
		}
		input.SiteOIDC = nil
	}

	ttl := 0
	if input.SiteAuthTTLHours != nil {
		ttl = *input.SiteAuthTTLHours
	} else if input.SiteOIDC != nil {
		ttl = 24
		if route.SiteOIDCSourceID != 0 {
			ttl = route.SiteAuthTTLHours
		}
	} else if !input.BasicAuthEnabled && route.SiteOIDCSourceID == 0 && route.SiteAuthTTLHours > 0 {
		// Older clients omit the field when editing other route settings.
		ttl = route.SiteAuthTTLHours
		input.BasicAuthUsername = route.BasicAuthUsername
		input.BasicAuthPassword = route.BasicAuthPassword
	}
	input.BasicAuthUsername = strings.TrimSpace(input.BasicAuthUsername)
	input.BasicAuthPassword = strings.TrimSpace(input.BasicAuthPassword)
	if err := validateProxyRouteAuth(input, ttl); err != nil {
		return err
	}
	if err := applySiteOIDCPolicy(ctx, route, input.SiteOIDC); err != nil {
		return err
	}
	if ttl > 0 {
		if route.SiteAuthKey == "" || route.SiteAuthTTLHours != ttl ||
			route.BasicAuthUsername != input.BasicAuthUsername || route.BasicAuthPassword != input.BasicAuthPassword {
			var key [siteAuthKeyBytes]byte
			_, _ = rand.Read(key[:]) // crypto/rand.Read never fails in supported Go runtimes.
			route.SiteAuthKey = hex.EncodeToString(key[:])
		}
	} else {
		route.SiteAuthKey = ""
	}
	route.SiteAuthTTLHours = ttl
	if ttl == 0 && !input.BasicAuthEnabled {
		input.BasicAuthUsername = ""
		input.BasicAuthPassword = ""
	}
	return nil
}

func validateProxyRouteAuth(input *Input, ttl int) error {
	if ttl < 0 || ttl > maxSiteAuthTTLHours {
		return badRequestError(errProxyRouteSiteAuthTTL)
	}
	if ttl > 0 && !input.EnableHTTPS {
		return badRequestError(errProxyRouteSiteAuthHTTPS)
	}
	if ttl > 0 && input.BasicAuthEnabled {
		return badRequestError(errProxyRouteSiteAuthMode)
	}
	if input.SiteOIDC != nil {
		if ttl == 0 || input.BasicAuthUsername != "" || input.BasicAuthPassword != "" {
			return badRequestError(errProxyRouteOIDCMode)
		}
		return nil
	}
	if ttl > 0 && (input.BasicAuthUsername == "" || input.BasicAuthPassword == "" ||
		len(input.BasicAuthUsername) > maxSiteAuthCredentialBytes || len(input.BasicAuthPassword) > maxSiteAuthCredentialBytes ||
		strings.ContainsRune(input.BasicAuthUsername, 0) || strings.ContainsRune(input.BasicAuthPassword, 0)) {
		return badRequestError(errProxyRouteSiteAuthCredentials)
	}
	if input.BasicAuthEnabled && (input.BasicAuthUsername == "" || input.BasicAuthPassword == "") {
		return badRequestError(errProxyRouteBasicAuth)
	}
	return nil
}

func populateProxyRouteFields(route *cpsite.ProxyRoute, input Input, resolved resolvedRouteFields) {
	route.SiteName = resolved.siteName
	route.OriginID = resolved.originID
	route.OriginURL = ""
	if len(resolved.upstreams) != 0 {
		route.OriginURL = resolved.upstreams[0]
	}
	route.OriginHost = resolved.originHost
	route.Upstreams = resolved.jsonFields.upstreamsJSON
	route.Enabled = input.Enabled
	route.EnableHTTPS = input.EnableHTTPS
	route.RedirectHTTP = input.RedirectHTTP
	route.LimitConnPerServer = resolved.limitConnPerServer
	route.LimitConnPerIP = resolved.limitConnPerIP
	route.LimitRate = resolved.limitRate
	route.LimitReqPerIP = resolved.limitReqPerIP
	route.CacheEnabled = input.CacheEnabled
	route.CachePolicy = normalizeCachePolicy(input.CacheEnabled, resolved.cachePolicy)
	route.CacheRules = resolved.jsonFields.cacheRulesJSON
	route.CustomHeaders = resolved.jsonFields.customHeadersJSON
	route.BasicAuthEnabled = input.BasicAuthEnabled
	route.BasicAuthUsername = input.BasicAuthUsername
	route.BasicAuthPassword = input.BasicAuthPassword
	route.UpstreamType = resolved.upstreamType
}

func applyProxyRouteHTTP2(route *cpsite.ProxyRoute, input Input) {
	if input.EnableHTTP2 != nil {
		route.EnableHTTP2 = *input.EnableHTTP2
	} else if route.ID == 0 {
		route.EnableHTTP2 = true
	}
}

func applyProxyRouteUpstreamType(ctx context.Context, route *cpsite.ProxyRoute, upstreamType string, input Input) error {
	route.PagesProjectID = nil
	route.ComputeProjectID = nil
	route.ComputeRegionID = 0
	if upstreamType != edgeconfig.UpstreamTypeTunnel {
		route.TunnelID = nil
		route.TunnelTargetAddr = ""
		route.TunnelTargetProtocol = ""
		route.TunnelOptionsJSON = "{}"
	}
	switch upstreamType {
	case edgeconfig.UpstreamTypeTunnel:
		tunnelID, err := normalizeTunnelID(input.TunnelID)
		if err != nil {
			return err
		}
		optionsJSON, err := normalizeTunnelOptionsJSON(input.TunnelOptionsJSON)
		if err != nil {
			return err
		}
		if err := validateTunnelRouteInput(ctx, tunnelID, input.TunnelTargetAddr, input.TunnelTargetProtocol); err != nil {
			return err
		}
		route.TunnelID = tunnelID
		route.TunnelTargetAddr = strings.TrimSpace(input.TunnelTargetAddr)
		route.TunnelTargetProtocol = edgeconfig.NormalizeTunnelTargetProtocol(input.TunnelTargetProtocol)
		route.TunnelOptionsJSON = optionsJSON
	case edgeconfig.UpstreamTypePages:
		route.PagesProjectID = input.PagesProjectID
	case edgeconfig.UpstreamTypeCompute:
		route.ComputeProjectID = input.ComputeProjectID
		route.ComputeRegionID = input.ComputeRegionID
	}
	return nil
}
