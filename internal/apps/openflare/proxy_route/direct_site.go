// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package proxy_route

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

const (
	urlPortBitSize = 16
	urlPortBase    = 10
)

// Errors from direct site changes that can be presented to operators.
var (
	ErrInvalidDirectSite = errors.New("invalid direct site configuration")
	ErrNotDirectSite     = errors.New("the site uses a tunnel or Pages upstream")
	ErrSiteConflict      = errors.New("the site name or domain is already in use")
)

// CreateDirectSite validates and creates a site with direct upstream URLs.
func CreateDirectSite(ctx context.Context, input Input) (*View, error) {
	upstreams, err := validateDirectUpstreams(input.Upstreams, input.OriginHost)
	if err != nil {
		return nil, err
	}
	input.OriginURL, input.Upstreams = upstreams[0], upstreams[1:]
	view, err := CreateProxyRoute(ctx, input)
	if err == nil {
		return view, nil
	}
	return nil, mapDirectSiteError(err)
}

func mapDirectSiteError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return gorm.ErrRecordNotFound
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusConflict:
			return ErrSiteConflict
		case http.StatusNotFound:
			return gorm.ErrRecordNotFound
		case http.StatusBadRequest:
			return fmt.Errorf("%w: %s", ErrInvalidDirectSite, err)
		}
	}
	return err
}

func validateDirectUpstreams(upstreams []string, originHost string) ([]string, error) {
	if len(upstreams) == 0 {
		return nil, fmt.Errorf("%w: at least one upstream URL is required", ErrInvalidDirectSite)
	}
	for _, upstream := range upstreams {
		parsed, err := url.Parse(upstream)
		if err != nil || parsed.User != nil || parsed.Hostname() == "" || strings.Contains(upstream, "#") || parsed.RawQuery != "" || parsed.ForceQuery {
			return nil, fmt.Errorf("%w: upstreams must be HTTP(S) URLs without credentials, query strings or fragments", ErrInvalidDirectSite)
		}
		if port := parsed.Port(); port != "" {
			value, err := strconv.ParseUint(port, urlPortBase, urlPortBitSize)
			if err != nil || value == 0 {
				return nil, fmt.Errorf("%w: an explicit upstream port must be between 1 and 65535", ErrInvalidDirectSite)
			}
		} else if strings.HasSuffix(parsed.Host, ":") {
			return nil, fmt.Errorf("%w: an explicit upstream port must not be empty", ErrInvalidDirectSite)
		}
	}
	normalized, err := normalizeUpstreams("", upstreams)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidDirectSite, err)
	}
	if err := validateOriginHost(originHost); err != nil || strings.ContainsAny(originHost, "@?#") {
		return nil, fmt.Errorf("%w: origin_host must be a hostname or address with an optional port", ErrInvalidDirectSite)
	}
	return normalized, nil
}

// SetDirectUpstreams replaces only the upstream fields of an existing direct site.
func SetDirectUpstreams(ctx context.Context, id uint, upstreams []string, originHost *string) (*View, error) {
	host := ""
	if originHost != nil {
		host = *originHost
	}
	normalized, err := validateDirectUpstreams(upstreams, host)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	err = db.WithinTx(ctx, func(txCtx context.Context) error {
		route, err := cpsite.LockRoute(txCtx, id)
		if err != nil {
			return err
		}
		if edgeconfig.NormalizeUpstreamType(route.UpstreamType) != edgeconfig.UpstreamTypeDirect {
			return ErrNotDirectSite
		}
		route.OriginURL, route.Upstreams = normalized[0], string(encoded)
		if originHost != nil {
			route.OriginHost = host
		}
		route.OriginID = nil
		return cpsite.UpdateDirectRouteUpstreams(txCtx, route)
	})
	if err != nil {
		return nil, err
	}
	return GetProxyRoute(ctx, id)
}

// BindDomain adds a hostname to one site without removing existing bindings.
func BindDomain(ctx context.Context, routeID, domainID uint) (*model.ZoneDomain, error) {
	var domain *model.ZoneDomain
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		route, err := cpsite.LockRoute(txCtx, routeID)
		if err != nil {
			return err
		}
		domain, err = cpsite.LockZoneDomain(txCtx, domainID)
		if err != nil {
			return err
		}
		if route.EnableHTTPS {
			if domain.CertID == nil {
				return fmt.Errorf("%w: %s", ErrInvalidDirectSite, errProxyRouteCertRequired)
			}
			certificate, err := cpcert.GetCertificateByID(txCtx, *domain.CertID)
			if err != nil {
				return err
			}
			if err := validateCertificateCoverage(certificate, []string{domain.Domain}); err != nil {
				return fmt.Errorf("%w: the selected certificate must cover the domain", ErrInvalidDirectSite)
			}
		}
		if err := cpsite.BindZoneDomain(txCtx, domain, routeID); err != nil {
			return err
		}
		domain.ProxyRouteID = &routeID
		return nil
	})
	return domain, err
}
