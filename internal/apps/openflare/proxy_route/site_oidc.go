// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

const maxSiteOIDCListEntries = 100

// SiteOIDCConfig permits an exact subject or a verified email. Two empty lists allow all users of the source.
// Uses validate:"required" (not binding:"required") so Swagger marks keys required without Gin rejecting
// source_id:0 or empty allowlist slices that UnmarshalJSON intentionally allows.
type SiteOIDCConfig struct {
	// Use zero with two empty lists to remove OIDC when changing authentication modes.
	SourceID uint64   `json:"source_id" validate:"required"`
	Subjects []string `json:"subjects" validate:"required"`
	Emails   []string `json:"emails" validate:"required"`
}

// UnmarshalJSON distinguishes deliberate removal and unrestricted access from an incomplete policy.
func (c *SiteOIDCConfig) UnmarshalJSON(data []byte) error {
	var wire struct {
		SourceID *uint64  `json:"source_id"`
		Subjects []string `json:"subjects"`
		Emails   []string `json:"emails"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.SourceID == nil || wire.Subjects == nil || wire.Emails == nil {
		return errors.New(errProxyRouteOIDCConfig)
	}
	*c = SiteOIDCConfig{SourceID: *wire.SourceID, Subjects: wire.Subjects, Emails: wire.Emails}
	return nil
}

func resolveSiteOIDCConfig(route *cpsite.ProxyRoute, policy *SiteOIDCConfig) (*SiteOIDCConfig, error) {
	if policy == nil {
		// Missing or null is not consent to remove or replace an existing policy.
		return decodeStoredSiteOIDC(route)
	}
	if policy.SourceID != 0 {
		return policy, nil
	}
	if len(policy.Subjects) != 0 || len(policy.Emails) != 0 {
		return nil, badRequestError(errProxyRouteOIDCSource)
	}
	return nil, nil
}

func decodeStoredSiteOIDC(route *cpsite.ProxyRoute) (*SiteOIDCConfig, error) {
	if route.SiteOIDCSourceID == 0 {
		return nil, nil
	}
	config := &SiteOIDCConfig{SourceID: route.SiteOIDCSourceID}
	if err := json.Unmarshal([]byte(route.SiteOIDCSubjects), &config.Subjects); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(route.SiteOIDCEmails), &config.Emails); err != nil {
		return nil, err
	}
	if config.Subjects == nil || config.Emails == nil {
		return nil, errors.New(errProxyRouteOIDCConfig)
	}
	return config, nil
}

func applySiteOIDCPolicy(ctx context.Context, route *cpsite.ProxyRoute, config *SiteOIDCConfig, explicit bool) error {
	if config == nil {
		if route.SiteOIDCSourceID != 0 {
			route.SiteOIDCSourceID = 0
			route.SiteOIDCIssuer, route.SiteOIDCSubjects, route.SiteOIDCEmails = "", "", ""
			route.SiteAuthKey = ""
		}
		return nil
	}
	if !explicit && route.SiteOIDCSourceID == config.SourceID {
		// Preserve stored policy intact when the caller omitted site_oidc; runtime auth still rejects inactive sources.
		return nil
	}
	subjects, err := encodeSiteOIDCList(config.Subjects, false)
	if err != nil {
		return err
	}
	emails, err := encodeSiteOIDCList(config.Emails, true)
	if err != nil {
		return err
	}
	issuer, err := siteOIDCIssuer(db.WithPrimaryReads(ctx), config.SourceID)
	if err != nil {
		return err
	}
	// A source can be edited independently. Never transfer a subject allowlist to a different issuer.
	if route.SiteOIDCSourceID == config.SourceID && route.SiteOIDCIssuer != issuer {
		return badRequestError(errProxyRouteOIDCIssuer)
	}
	if route.SiteOIDCSourceID != config.SourceID || route.SiteOIDCSubjects != subjects || route.SiteOIDCEmails != emails {
		route.SiteAuthKey = ""
	}
	route.SiteOIDCSourceID, route.SiteOIDCIssuer = config.SourceID, issuer
	route.SiteOIDCSubjects, route.SiteOIDCEmails = subjects, emails
	return nil
}

func siteOIDCIssuer(ctx context.Context, sourceID uint64) (string, error) {
	if sourceID > math.MaxInt64 {
		return "", badRequestError(errProxyRouteOIDCSource)
	}
	source, err := identity.GetAuthSourceByID(ctx, sourceID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", badRequestError(errProxyRouteOIDCSource)
	}
	if err != nil {
		return "", err
	}
	issuer := oauth.NormalizeOIDCIssuer(source.OpenIDDiscoveryURL)
	u, err := url.Parse(issuer)
	if !source.IsActive || source.Type != identity.AuthSourceTypeOIDC || source.Validate() != nil ||
		err != nil || !strings.HasPrefix(issuer, "https://") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(issuer, "?#") {
		return "", badRequestError(errProxyRouteOIDCSource)
	}
	values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyServerAddress})
	if err != nil {
		return "", err
	}
	if _, err := edgeconfig.SiteOIDCOrigin(values[model.ConfigKeyServerAddress]); err != nil {
		return "", badRequestError(errProxyRouteOIDCOrigin)
	}
	return issuer, nil
}

func encodeSiteOIDCList(values []string, emails bool) (string, error) {
	if len(values) == 0 {
		return "[]", nil
	}
	if len(values) > maxSiteOIDCListEntries {
		return "", badRequestError(errProxyRouteOIDCLists)
	}
	var normalized []string
	for i, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || len(value) > 255 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", badRequestError(errProxyRouteOIDCLists)
		}
		if emails {
			value = strings.ToLower(value)
			addr, err := mail.ParseAddress(value)
			_, domain, _ := strings.Cut(value, "@")
			if err != nil || addr.Address != value || !strings.Contains(domain, ".") {
				return "", badRequestError(errProxyRouteOIDCLists)
			}
		}
		if value != raw {
			if normalized == nil {
				normalized = slices.Clone(values)
			}
			normalized[i] = value
		}
	}
	if normalized != nil {
		values = normalized
	}
	data, err := json.Marshal(values)
	return string(data), err
}
