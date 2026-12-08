// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

const ip2LocationBaseURL = "https://api.ip2location.io"

// IP2LocationService resolves geographic information using the IP2Location.io
// IP geolocation web service. It works without an API key (keyless use is
// limited to 1,000 queries per day).
type IP2LocationService struct {
	Client  *http.Client
	BaseURL string
}

// ip2LocationResponse holds the fields of the free IP2Location.io response
// that OpenFlare uses. Fields are null for private or reserved addresses.
type ip2LocationResponse struct {
	CountryCode *string  `json:"country_code"`
	CountryName *string  `json:"country_name"`
	RegionName  *string  `json:"region_name"`
	CityName    *string  `json:"city_name"`
	Latitude    *float64 `json:"latitude"`
	Longitude   *float64 `json:"longitude"`
}

// NewIP2LocationService creates an IP2LocationService backed by the shared HTTP pool.
func NewIP2LocationService() (*IP2LocationService, error) {
	return &IP2LocationService{
		Client:  httppool.NewClient(defaultWebGeoTimeout),
		BaseURL: ip2LocationBaseURL,
	}, nil
}

// Name returns the provider identifier for the IP2Location.io service.
func (s *IP2LocationService) Name() string {
	return "ip2location.io"
}

// GetGeoInfo looks up the location of ip with the IP2Location.io API.
func (s *IP2LocationService) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	base := s.BaseURL
	if base == "" {
		base = ip2LocationBaseURL
	}
	apiURL := fmt.Sprintf("%s/?ip=%s", base, url.QueryEscape(ip.String()))

	apiResp, err := fetchGeoJSON[ip2LocationResponse](s.Client, s.Name(), apiURL)
	if err != nil {
		return nil, err
	}
	isoCode := strings.TrimSpace(derefString(apiResp.CountryCode))
	if isoCode == "" {
		return nil, fmt.Errorf("ip2location.io returned empty geo info for ip: %s", ip.String())
	}

	info := &GeoInfo{
		ISOCode: isoCode,
		Name:    formatIP2LocationName(*apiResp),
	}
	if apiResp.Latitude != nil && apiResp.Longitude != nil {
		info.Latitude = float64Pointer(*apiResp.Latitude)
		info.Longitude = float64Pointer(*apiResp.Longitude)
	}
	return info, nil
}

// UpdateDatabase is a no-op because IP2Location.io is a web service.
func (s *IP2LocationService) UpdateDatabase() error {
	return nil
}

// Close is a no-op because there is no persistent connection to release.
func (s *IP2LocationService) Close() error {
	return nil
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// formatIP2LocationName joins city, region and country name, skipping empty
// parts and repeated values (for example city-states).
func formatIP2LocationName(resp ip2LocationResponse) string {
	parts := make([]string, 0, 3) //nolint:mnd // 3 parts: city, region, country
	for _, part := range []string{
		derefString(resp.CityName),
		derefString(resp.RegionName),
		derefString(resp.CountryName),
	} {
		part = strings.TrimSpace(part)
		if part == "" || (len(parts) > 0 && strings.EqualFold(parts[len(parts)-1], part)) {
			continue
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}
