// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	errProxyRouteComputeProjectRequired = "computeProjectRequired"
	errProxyRouteComputeProjectNotFound = "computeProjectNotFound"
)

const (
	errProxyRouteNotFound            = "proxy route not found"
	errProxyRouteOperationFailed     = "Failed to process proxy route request"
	errProxyRouteIdentityExists      = "proxy route identity already exists"
	errProxyRouteSiteNameExists      = "site_name already exists"
	errProxyRouteSiteNameEmpty       = "site_name cannot be empty"
	errProxyRouteZoneDomainsRequired = "at least one zone domain is required"
	errProxyRouteZoneDomainNotFound  = "selected zone domain does not exist"
	errProxyRouteZoneDomainDuplicate = "zone_domain_ids must not contain duplicates"
	errProxyRouteZoneDomainBound     = "selected zone domain is already bound to another proxy route"
	errProxyRouteOriginEmpty         = "origin_url cannot be empty"
	errProxyRouteOriginInvalid       = "origin URL format is invalid"
	errProxyRouteOriginScheme        = "origin URL must start with http:// or https://"
	errProxyRouteOriginHostInvalid   = "origin_host format is invalid"
	errProxyRouteUpstreamRequired    = "at least one upstream is required"
	errProxyRouteUpstreamScheme      = "all upstreams must use the same scheme"
	errProxyRouteUpstreamPath        = "multi-upstream mode does not support origin paths"
	errProxyRouteUpstreamQuery       = "multi-upstream mode does not support origin query strings"
	errProxyRouteOriginNotFound      = "selected origin does not exist"
	errProxyRouteCertNotFound        = "selected certificate does not exist"
	errProxyRouteCertRequired        = "must select a certificate when HTTPS is enabled"
	errProxyRouteCertDomainLength    = "domain_cert_ids must match domains length"
	errProxyRouteRedirectHTTP        = "redirect_http requires enable_https"
	errProxyRouteBasicAuth           = "basic_auth_username and basic_auth_password cannot be empty when basic auth is enabled"
	errProxyRouteSiteAuthTTL         = "site_auth_ttl_hours must be between 0 and 720"
	errProxyRouteSiteAuthHTTPS       = "site authentication requires HTTPS"
	errProxyRouteSiteAuthMode        = "site authentication and Basic Auth cannot both be enabled"
	errProxyRouteSiteAuthCredentials = "site authentication requires a username and password of at most 255 bytes each"
	errProxyRouteAuthChanged         = "site authentication changed; reload the site before saving"
	errProxyRouteOIDCSource          = "site_oidc requires an active OIDC source with a valid issuer"
	errProxyRouteOIDCIssuer          = "the OIDC source issuer has changed; select a different source"
	errProxyRouteOIDCOrigin          = "site_oidc requires an HTTPS server_address without a path"
	errProxyRouteOIDCConfig          = "site_oidc requires a source_id and explicit subjects and emails arrays"
	errProxyRouteOIDCLists           = "site_oidc allows at most 100 nonempty subjects and 100 valid email addresses"
	errProxyRouteOIDCMode            = "OIDC requires a session TTL of 1 to 720 hours and does not accept a username or password"
	errProxyRouteOIDCConsole         = "manage OIDC authentication in the web console"
	errProxyRouteLimitRate           = "limit_rate must be a number or use the 512k / 1m format, or -1 to disable"
	errProxyRouteCachePolicy         = "cache policy is not supported"
	errProxyRouteCacheSuffix         = "cache suffix format is invalid"
	errProxyRouteCachePath           = "cache path rule format is invalid"
	errProxyRouteCachePathTooLong    = "cache path rule is too long"
	errProxyRouteCacheSuffixReq      = "at least one suffix is required"
	errProxyRouteCachePrefixReq      = "at least one path prefix is required"
	errProxyRouteCacheExactReq       = "at least one exact path is required"
	errProxyRouteCacheShareScope     = "cache share scope is not supported"
	errProxyRouteCachePublicPathsReq = "at least one public path is required for public_paths share scope"
	errProxyRouteCachePathTraversal  = "cache path rule must not contain traversal segments or backslashes"
	errProxyRouteCachePurgeHost      = "cache purge host must be a concrete domain bound to this route"
	errProxyRouteCachePurgeMode      = "cache purge mode must be site, prefix, or url"
	errProxyRouteCachePurgeTargetReq = "cache purge target is required for prefix or url mode"
	errProxyRouteCacheQueryMode      = "cache key query mode is not supported"
	errProxyRouteCacheQueryParamsReq = "at least one query parameter pattern is required for ignore_list or include_list mode"
	errProxyRouteCacheQueryParam     = "cache key query parameter pattern format is invalid"
	errProxyRouteCacheExtraVary      = "cache extra vary header is invalid or forbidden"
	errProxyRouteSignedURLSecret     = "signed URL secret must be 16 to 256 bytes without whitespace" //nolint:gosec // validation error message, not a credential
	errProxyRouteSignedURLParams     = "signed URL sign_param and expires_param must be valid and distinct"
	errProxyRouteSignedURLSkew       = "signed URL clock_skew_sec must be between 0 and 300"
	errProxyRouteHeaderKeyEmpty      = "custom header key cannot be empty"
	errProxyRouteHeaderKeyInvalid    = "custom header key format is invalid"
	errProxyRouteHeaderNewline       = "custom headers cannot contain newlines"
	errProxyRouteTunnelIDReq         = "tunnel_id is required for tunnel upstream"
	errProxyRouteTunnelMissing       = "tunnel does not exist"
	errProxyRouteTunnelOptions       = "tunnel_options_json must be a valid JSON object"
	errProxyRouteTunnelAddrReq       = "tunnel_target_addr is required for tunnel upstream"
	errProxyRouteTunnelProtocol      = "tunnel_target_protocol must be http or https"
	errProxyRoutePagesProjectReq     = "pages_project_id is required for Pages upstream"
	errProxyRoutePagesNotFound       = "pages project was not found"
	errProxyRoutePagesDisabled       = "pages project is disabled"
	errProxyRoutePagesNoDeploy       = "pages project has no active deployment"
	errProxyRouteOriginSchemeOnly    = "origin protocol must be http or https"
	errProxyRouteOriginPort          = "invalid port format"
	errProxyRouteOriginPortEmpty     = "port must not be empty"
	errProxyRouteOriginURI           = "origin path must start with / or ?"
	errProxyRouteOriginURIProto      = "origin path must not contain a protocol"
)

type apiError struct {
	status int
	msg    string
	err    error
}

func (e *apiError) Error() string {
	if e == nil {
		return ""
	}
	if e.msg != "" {
		return e.msg
	}
	if e.err != nil {
		return e.err.Error()
	}
	return ""
}

func (e *apiError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// StatusCode returns the HTTP status code associated with this error.
func (e *apiError) StatusCode() int { return e.status }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func badRequestWrap(err error) error {
	if err == nil {
		return nil
	}
	return &apiError{status: http.StatusBadRequest, err: err}
}

func notFoundError(msg string, err error) error {
	return &apiError{status: http.StatusNotFound, msg: msg, err: err}
}

func conflictError(msg string) error {
	return &apiError{status: http.StatusConflict, msg: msg}
}

func handleLogicError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.AbortNotFound(c, errProxyRouteNotFound)
		return true
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, apiErr.Error())
		case http.StatusNotFound:
			response.AbortNotFound(c, apiErr.Error())
		case http.StatusConflict:
			response.AbortConflict(c, apiErr.Error())
		default:
			logger.ErrorF(c.Request.Context(), "[ProxyRoute] operation failed: %v", err)
			response.AbortInternal(c, errProxyRouteOperationFailed)
		}
		return true
	}
	logger.ErrorF(c.Request.Context(), "[ProxyRoute] operation failed: %v", err)
	response.AbortInternal(c, errProxyRouteOperationFailed)
	return true
}
