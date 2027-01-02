// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"

	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
	"gorm.io/gorm"
)

var proxyHeaderKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var proxyRouteLimitRatePattern = regexp.MustCompile(`^\d+[kKmM]?$`)
var proxyRouteLimitReqPattern = regexp.MustCompile(`^\d+r/[sm]$`)

const (
	proxyRouteCachePolicyStatic     = "static"
	proxyRouteCachePolicyAll        = "all"
	proxyRouteCachePolicyURL        = "url" // legacy alias of all
	proxyRouteCachePolicySuffix     = "suffix"
	proxyRouteCachePolicyPathPrefix = "path_prefix"
	proxyRouteCachePolicyPathExact  = "path_exact"
	maxCacheScopePaths              = 128
	maxCacheScopePathLength         = 2048
	proxyRouteSchemeHTTP            = "http"
	proxyRouteSchemeHTTPS           = "https"
	originURIPathQueryParts         = 2
	maxOriginPort                   = 65535
)

func validateOriginAddress(address string) error {
	err := routeidentity.ValidateOriginAddress(address)
	if err == nil {
		return nil
	}
	if errors.Is(err, routeidentity.ErrOriginAddressRequired) {
		return badRequestError(errProxyRouteOriginEmpty)
	}
	return badRequestError(errProxyRouteOriginInvalid)
}

func normalizeOriginPort(raw string) (string, error) {
	port := strings.TrimSpace(raw)
	if port == "" {
		return "", badRequestError(errProxyRouteOriginPortEmpty)
	}
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > maxOriginPort {
		return "", badRequestError(errProxyRouteOriginPort)
	}
	return strconv.Itoa(value), nil
}

func normalizeOriginScheme(raw string) (string, error) {
	scheme := strings.ToLower(strings.TrimSpace(raw))
	switch scheme {
	case proxyRouteSchemeHTTP, proxyRouteSchemeHTTPS:
		return scheme, nil
	default:
		return "", badRequestError(errProxyRouteOriginSchemeOnly)
	}
}

func normalizeOriginURI(raw string) (string, error) {
	uri := strings.TrimSpace(raw)
	if uri == "" {
		return "", nil
	}
	if strings.Contains(uri, "://") {
		return "", badRequestError(errProxyRouteOriginURIProto)
	}
	if !strings.HasPrefix(uri, "/") && !strings.HasPrefix(uri, "?") {
		return "", badRequestError(errProxyRouteOriginURI)
	}
	return uri, nil
}

func buildOriginURLFromParts(scheme, address, port, uri string) (string, error) {
	normalizedScheme, err := normalizeOriginScheme(scheme)
	if err != nil {
		return "", err
	}
	normalizedAddress := routeidentity.NormalizeOriginAddress(address)
	if err := validateOriginAddress(normalizedAddress); err != nil {
		return "", err
	}
	normalizedPort, err := normalizeOriginPort(port)
	if err != nil {
		return "", err
	}
	normalizedURI, err := normalizeOriginURI(uri)
	if err != nil {
		return "", err
	}

	parsed := &url.URL{
		Scheme: normalizedScheme,
		Host:   routeidentity.JoinOriginHostPort(normalizedAddress, normalizedPort),
	}
	if normalizedURI != "" {
		if after, ok := strings.CutPrefix(normalizedURI, "?"); ok {
			parsed.RawQuery = after
		} else {
			pathQuery := strings.SplitN(normalizedURI, "?", originURIPathQueryParts)
			parsed.Path = pathQuery[0]
			if len(pathQuery) > 1 {
				parsed.RawQuery = pathQuery[1]
			}
		}
	}
	return parsed.String(), nil
}

func extractOriginAddress(rawURL string) (string, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil {
		return "", badRequestWrap(fmt.Errorf("%s: %w", errProxyRouteOriginInvalid, err))
	}
	address := routeidentity.NormalizeOriginAddress(parsed.Hostname())
	if err := validateOriginAddress(address); err != nil {
		return "", err
	}
	return address, nil
}

func getOrCreateOriginByAddress(ctx context.Context, address string) (*cpsite.Origin, error) {
	normalizedAddress := routeidentity.NormalizeOriginAddress(address)
	if err := validateOriginAddress(normalizedAddress); err != nil {
		return nil, err
	}
	existing, err := cpsite.GetOriginByAddress(ctx, normalizedAddress)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	origin := &cpsite.Origin{
		Name:    normalizedAddress,
		Address: normalizedAddress,
		Remark:  "",
	}
	if err := cpsite.CreateOriginRecord(ctx, origin); err != nil {
		if db.IsUniqueConstraintError(err) {
			return cpsite.GetOriginByAddress(ctx, normalizedAddress)
		}
		return nil, err
	}
	return origin, nil
}

func parseLeafCertificate(certPEM string) (*x509.Certificate, error) {
	certPEMBlock, _ := pem.Decode([]byte(certPEM))
	if certPEMBlock == nil {
		return nil, badRequestError(errProxyRouteCertNotFound)
	}
	leaf, err := x509.ParseCertificate(certPEMBlock.Bytes)
	if err != nil {
		return nil, badRequestWrap(err)
	}
	return leaf, nil
}

var errCertificateCoverage = errors.New("certificate does not cover domain")

func validateCertificateCoverage(certificate *cpcert.TLSCertificate, domains []string) error {
	if certificate == nil {
		return notFoundError(errProxyRouteCertNotFound, nil)
	}
	leaf, err := parseLeafCertificate(certificate.CertPEM)
	if err != nil {
		return err
	}
	for _, domain := range domains {
		if err := leaf.VerifyHostname(domain); err != nil {
			return badRequestWrap(fmt.Errorf("%w %s", errCertificateCoverage, domain))
		}
	}
	return nil
}

func loadProxyRouteZoneDomains(ctx context.Context, ids []uint) ([]cpsite.ZoneDomain, error) {
	if len(ids) == 0 {
		return nil, badRequestError(errProxyRouteZoneDomainsRequired)
	}
	seen := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			return nil, notFoundError(errProxyRouteZoneDomainNotFound, nil)
		}
		if _, ok := seen[id]; ok {
			return nil, badRequestError(errProxyRouteZoneDomainDuplicate)
		}
		seen[id] = struct{}{}
	}
	domains, err := cpsite.ListZoneDomainsByIDs(ctx, ids)
	if err != nil {
		if errors.Is(err, cpsite.ErrZoneDomainNotFound) {
			return nil, notFoundError(errProxyRouteZoneDomainNotFound, err)
		}
		return nil, err
	}
	return domains, nil
}

func validateProxyRouteSiteName(siteName string) error {
	if strings.TrimSpace(siteName) == "" {
		return badRequestError(errProxyRouteSiteNameEmpty)
	}
	return nil
}

func validateProxyRouteSiteNameUniqueness(ctx context.Context, route *cpsite.ProxyRoute, siteName string) error {
	currentID := uint(0)
	if route != nil {
		currentID = route.ID
	}
	exists, err := cpsite.ExistsProxyRouteBySiteName(ctx, siteName, currentID)
	if err != nil {
		return err
	}
	if exists {
		return conflictError(errProxyRouteSiteNameExists)
	}
	return nil
}

func validateProxyRouteZoneDomainCertificates(ctx context.Context, domains []cpsite.ZoneDomain, enableHTTPS bool) error {
	if !enableHTTPS {
		return nil
	}
	return validateBoundCertificates(domains, func(id uint) (*cpcert.TLSCertificate, error) {
		return cpcert.GetCertificateByID(ctx, id)
	})
}

func validateBoundCertificates(domains []cpsite.ZoneDomain, lookup func(uint) (*cpcert.TLSCertificate, error)) error {
	for _, domain := range domains {
		if domain.CertID == nil || *domain.CertID == 0 {
			return badRequestError(errProxyRouteCertRequired)
		}
		certificate, err := lookup(*domain.CertID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return notFoundError(errProxyRouteCertNotFound, err)
			}
			return err
		}
		if err := validateCertificateCoverage(certificate, []string{domain.Domain}); err != nil {
			return err
		}
	}
	return nil
}

func normalizeProxyRouteLimitConnValue(value int, field string) (int, error) {
	if value < -1 {
		return 0, badRequestError(fmt.Sprintf("%s must be greater than or equal to -1", field))
	}
	return value, nil
}

func normalizeProxyRouteLimitRate(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || normalized == "0" {
		return "", nil
	}
	if normalized == "-1" {
		return "-1", nil
	}
	if !proxyRouteLimitRatePattern.MatchString(normalized) {
		return "", badRequestError(errProxyRouteLimitRate)
	}
	if strings.TrimRight(normalized, "km") == "" {
		return "", nil
	}
	return normalized, nil
}

func normalizeProxyRouteLimitReqPerIP(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || normalized == "0" {
		return "", nil
	}
	if normalized == "-1" {
		return "-1", nil
	}
	if !proxyRouteLimitReqPattern.MatchString(normalized) {
		return "", badRequestError("invalid request rate; use a rate such as 10r/s or 100r/m, or -1 to disable")
	}
	return normalized, nil
}

func hasStructuredOriginInput(input Input) bool {
	return (input.OriginID != nil && *input.OriginID != 0) ||
		strings.TrimSpace(input.OriginScheme) != "" ||
		strings.TrimSpace(input.OriginAddress) != "" ||
		strings.TrimSpace(input.OriginPort) != "" ||
		strings.TrimSpace(input.OriginURI) != ""
}

func normalizeCustomHeaders(headers []CustomHeaderInput) ([]CustomHeaderInput, error) {
	if len(headers) == 0 {
		return []CustomHeaderInput{}, nil
	}
	normalized := make([]CustomHeaderInput, 0, len(headers))
	for _, header := range headers {
		key := strings.TrimSpace(header.Key)
		value := strings.TrimSpace(header.Value)
		if key == "" && value == "" {
			continue
		}
		if key == "" {
			return nil, badRequestError(errProxyRouteHeaderKeyEmpty)
		}
		if !proxyHeaderKeyPattern.MatchString(key) {
			return nil, badRequestError(errProxyRouteHeaderKeyInvalid)
		}
		if strings.ContainsAny(key, "\r\n") || strings.ContainsAny(value, "\r\n") {
			return nil, badRequestError(errProxyRouteHeaderNewline)
		}
		normalized = append(normalized, CustomHeaderInput{Key: key, Value: value})
	}
	return normalized, nil
}

func normalizeUpstreams(originURL string, upstreams []string) ([]string, error) {
	unique, err := edgeconfig.DedupeUpstreams(originURL, upstreams)
	if err != nil {
		return nil, badRequestError(errProxyRouteUpstreamRequired)
	}
	return validateUpstreamList(unique)
}

func validateUpstreamList(unique []string) ([]string, error) {
	normalized := make([]string, 0, len(unique))
	var scheme string
	multiUpstream := len(unique) > 1
	for _, item := range unique {
		if err := validateOriginURL(item); err != nil {
			return nil, err
		}
		parsed, err := url.ParseRequestURI(item)
		if err != nil {
			return nil, badRequestError(errProxyRouteOriginInvalid)
		}
		if multiUpstream && parsed.Path != "" && parsed.Path != "/" {
			return nil, badRequestError(errProxyRouteUpstreamPath)
		}
		if multiUpstream && parsed.RawQuery != "" {
			return nil, badRequestError(errProxyRouteUpstreamQuery)
		}
		if scheme == "" {
			scheme = parsed.Scheme
		} else if scheme != parsed.Scheme {
			return nil, badRequestError(errProxyRouteUpstreamScheme)
		}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		return nil, badRequestError(errProxyRouteUpstreamRequired)
	}
	return normalized, nil
}

func decodeStoredCustomHeaders(raw string) ([]CustomHeaderInput, error) {
	decoded, err := edgeconfig.DecodeStoredCustomHeaders(raw)
	if err != nil {
		return nil, badRequestError(err.Error())
	}
	headers := make([]CustomHeaderInput, len(decoded))
	for i, item := range decoded {
		headers[i] = CustomHeaderInput{Key: item.Key, Value: item.Value}
	}
	return normalizeCustomHeaders(headers)
}

// normalizeCachePolicy stores API write values.
// When enabling with empty/url policy, keep legacy "all" semantics so old rows
// and clients that omit policy do not silently narrow cache to static extensions.
// New UI should send policy=static explicitly when choosing the recommended default.
func normalizeCachePolicy(enabled bool, raw string) string {
	if !enabled {
		return ""
	}
	policy := strings.TrimSpace(strings.ToLower(raw))
	switch policy {
	case "", proxyRouteCachePolicyURL, proxyRouteCachePolicyAll:
		return proxyRouteCachePolicyAll
	case proxyRouteCachePolicyStatic:
		return proxyRouteCachePolicyStatic
	default:
		return policy
	}
}

// displayCachePolicy normalizes values for API list/get (and UI).
func displayCachePolicy(enabled bool, raw string) string {
	if !enabled {
		return ""
	}
	return normalizeCachePolicy(true, raw)
}

func normalizeCacheRules(enabled bool, rawPolicy string, rules []string) ([]string, error) {
	if !enabled {
		return []string{}, nil
	}
	policy := normalizeCachePolicy(enabled, rawPolicy)
	switch policy {
	case proxyRouteCachePolicyStatic, proxyRouteCachePolicyAll, proxyRouteCachePolicyURL:
		return []string{}, nil
	case proxyRouteCachePolicySuffix:
		return normalizeCacheSuffixRules(rules)
	case proxyRouteCachePolicyPathPrefix:
		return normalizeCachePathRules(rules, true)
	case proxyRouteCachePolicyPathExact:
		return normalizeCachePathRules(rules, false)
	default:
		return nil, badRequestError(errProxyRouteCachePolicy)
	}
}

func normalizeCacheSuffixRules(rules []string) ([]string, error) {
	normalized := make([]string, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		item := strings.TrimSpace(strings.TrimPrefix(rule, "."))
		if item == "" {
			continue
		}
		if strings.ContainsAny(item, "/\\ \t\r\n") {
			return nil, badRequestError(errProxyRouteCacheSuffix)
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		return nil, badRequestError(errProxyRouteCacheSuffixReq)
	}
	return normalized, nil
}

func normalizeCachePathRules(rules []string, allowPrefix bool) ([]string, error) {
	normalized := make([]string, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		item := strings.TrimSpace(rule)
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, "/") || strings.Contains(item, "://") || strings.ContainsAny(item, " \t\r\n") {
			return nil, badRequestError(errProxyRouteCachePath)
		}
		if !allowPrefix && strings.HasSuffix(item, "/") && len(item) > 1 {
			item = strings.TrimRight(item, "/")
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		if allowPrefix {
			return nil, badRequestError(errProxyRouteCachePrefixReq)
		}
		return nil, badRequestError(errProxyRouteCacheExactReq)
	}
	return normalized, nil
}

func normalizeCacheShareScope(enabled bool, raw string) (string, error) {
	if !enabled {
		return "", nil
	}
	scope := strings.TrimSpace(strings.ToLower(raw))
	switch scope {
	case "", edgeconfig.CacheShareScopeOriginExplicit:
		return edgeconfig.CacheShareScopeOriginExplicit, nil
	case edgeconfig.CacheShareScopePublicPaths, edgeconfig.CacheShareScopeEdgeProtected:
		return scope, nil
	default:
		return "", badRequestError(errProxyRouteCacheShareScope)
	}
}

func displayCacheShareScope(enabled bool, raw string) string {
	if !enabled {
		return ""
	}
	return edgeconfig.NormalizeCacheShareScope(raw)
}

func hasPathTraversalSegment(raw string) bool {
	containsTraversal := func(candidate string) bool {
		if strings.Contains(candidate, `\`) {
			return true
		}
		for seg := range strings.SplitSeq(candidate, "/") {
			if seg == "." || seg == ".." {
				return true
			}
		}
		return false
	}
	if containsTraversal(raw) {
		return true
	}
	decoded, err := url.PathUnescape(raw)
	return err == nil && decoded != raw && containsTraversal(decoded)
}

func normalizeCacheScopePaths(paths []string, requireNonEmpty bool, emptyErr string) ([]string, error) {
	normalized := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, "/") || strings.Contains(item, "://") || strings.ContainsAny(item, " \t\r\n") {
			return nil, badRequestError(errProxyRouteCachePath)
		}
		if len(item) > maxCacheScopePathLength {
			return nil, badRequestError(errProxyRouteCachePathTooLong)
		}
		if hasPathTraversalSegment(item) {
			return nil, badRequestError(errProxyRouteCachePathTraversal)
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		normalized = append(normalized, item)
	}
	if len(normalized) > maxCacheScopePaths {
		return nil, badRequestError(errProxyRouteCachePath)
	}
	if requireNonEmpty && len(normalized) == 0 {
		return nil, badRequestError(emptyErr)
	}
	return normalized, nil
}

func normalizeCachePublicPaths(enabled bool, scope string, paths []string) ([]string, error) {
	if !enabled || scope != edgeconfig.CacheShareScopePublicPaths {
		return []string{}, nil
	}
	return normalizeCacheScopePaths(paths, true, errProxyRouteCachePublicPathsReq)
}

func normalizeCacheExcludePaths(enabled bool, paths []string) ([]string, error) {
	if !enabled {
		return []string{}, nil
	}
	return normalizeCacheScopePaths(paths, false, "")
}

func decodeStoredCacheRules(raw string) ([]string, error) {
	rules, err := edgeconfig.DecodeStoredCacheRules(raw)
	if err != nil {
		return nil, badRequestError(err.Error())
	}
	return rules, nil
}

func decodeStoredCachePublicPaths(raw string) ([]string, error) {
	paths, err := edgeconfig.DecodeStoredCachePublicPaths(raw)
	if err != nil {
		return nil, badRequestError(err.Error())
	}
	return paths, nil
}

func decodeStoredCacheExcludePaths(raw string) ([]string, error) {
	paths, err := edgeconfig.DecodeStoredCacheExcludePaths(raw)
	if err != nil {
		return nil, badRequestError(err.Error())
	}
	return paths, nil
}

func decodeStoredUpstreams(raw string, fallbackOriginURL string) ([]string, error) {
	upstreams, err := edgeconfig.DecodeStoredUpstreams(raw, fallbackOriginURL)
	if err != nil {
		if strings.TrimSpace(raw) == "" {
			return nil, badRequestError(errProxyRouteUpstreamRequired)
		}
		return nil, badRequestError(err.Error())
	}
	return validateUpstreamList(upstreams)
}

func validateOriginURL(raw string) error {
	if raw == "" {
		return badRequestError(errProxyRouteOriginEmpty)
	}
	parsed, err := url.ParseRequestURI(raw)
	if err != nil {
		return badRequestError(errProxyRouteOriginInvalid)
	}
	if parsed.Scheme != proxyRouteSchemeHTTP && parsed.Scheme != proxyRouteSchemeHTTPS {
		return badRequestError(errProxyRouteOriginScheme)
	}
	if parsed.Host == "" {
		return badRequestError(errProxyRouteOriginInvalid)
	}
	return nil
}

func validateOriginHost(raw string) error {
	if raw == "" {
		return nil
	}
	if strings.ContainsAny(raw, "/\\ \t\r\n") || strings.Contains(raw, "://") {
		return badRequestError(errProxyRouteOriginHostInvalid)
	}
	parsed, err := url.Parse("//" + raw)
	if err != nil || parsed.Host == "" || parsed.Host != raw {
		return badRequestError(errProxyRouteOriginHostInvalid)
	}
	if parsed.Hostname() == "" {
		return badRequestError(errProxyRouteOriginHostInvalid)
	}
	return nil
}

func normalizeTunnelID(tunnelID *uint) (*uint, error) {
	if tunnelID != nil && *tunnelID != 0 {
		return tunnelID, nil
	}
	return nil, badRequestError(errProxyRouteTunnelIDReq)
}

func normalizeTunnelOptionsJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return "", badRequestError(errProxyRouteTunnelOptions)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return "", badRequestError(errProxyRouteTunnelOptions)
	}
	return string(encoded), nil
}

func validateTunnelRouteInput(ctx context.Context, tunnelID *uint, targetAddr, targetProtocol string) error {
	if tunnelID == nil || *tunnelID == 0 {
		return badRequestError(errProxyRouteTunnelIDReq)
	}
	if _, err := cptunnel.GetTunnelByID(ctx, *tunnelID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return notFoundError(errProxyRouteTunnelMissing, err)
		}
		return err
	}
	if strings.TrimSpace(targetAddr) == "" {
		return badRequestError(errProxyRouteTunnelAddrReq)
	}
	switch strings.ToLower(strings.TrimSpace(targetProtocol)) {
	case "", proxyRouteSchemeHTTP, proxyRouteSchemeHTTPS:
		return nil
	default:
		return badRequestError(errProxyRouteTunnelProtocol)
	}
}

func validatePagesRouteInput(ctx context.Context, projectID *uint) error {
	if projectID == nil || *projectID == 0 {
		return badRequestError(errProxyRoutePagesProjectReq)
	}
	return mapPagesRouteBindingError(pages.ValidateRouteBinding(ctx, *projectID))
}

func mapPagesRouteBindingError(err error) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return notFoundError(errProxyRoutePagesNotFound, err)
	case errors.Is(err, pages.ErrRouteProjectDisabled):
		return badRequestError(errProxyRoutePagesDisabled)
	case errors.Is(err, pages.ErrRouteProjectNoDeployment):
		return badRequestError(errProxyRoutePagesNoDeploy)
	default:
		return err
	}
}

func validateComputeRouteInput(ctx context.Context, projectID *uint) error {
	if projectID == nil || *projectID == 0 {
		return badRequestError(errProxyRouteComputeProjectRequired)
	}
	_, err := cpcompute.GetProject(ctx, *projectID)
	if errors.Is(err, cpcompute.ErrNotFound) {
		return notFoundError(errProxyRouteComputeProjectNotFound, err)
	}
	return err
}

func lockComputeRegionForRoute(ctx context.Context, route *cpsite.ProxyRoute) error {
	if route.ComputeProjectID == nil {
		return nil
	}
	err := cpcompute.LockRegionForRoute(ctx, *route.ComputeProjectID, route.ComputeRegionID)
	if errors.Is(err, cpcompute.ErrNotFound) {
		return badRequestError("invalidComputeRegion")
	}
	return err
}
