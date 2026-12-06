// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

// IPInfoService resolves geographic information using the ipinfo.io service.
type IPInfoService struct {
	Client  *http.Client
	BaseURL string
}

type ipInfoResponse struct {
	IP          string `json:"ip"`
	Hostname    string `json:"hostname"`
	City        string `json:"city"`
	Region      string `json:"region"`
	Country     string `json:"country"`
	CountryCode string `json:"countryCode"`
	Loc         string `json:"loc"`
	Org         string `json:"org"`
	Postal      string `json:"postal"`
	Timezone    string `json:"timezone"`
}

// NewIPInfoService 创建并返回一个 IPInfoService 的新实例。
func NewIPInfoService() (*IPInfoService, error) {
	return &IPInfoService{
		Client:  httppool.NewClient(defaultWebGeoTimeout),
		BaseURL: "https://ipinfo.io",
	}, nil
}

// Name 返回服务的名称。
func (s *IPInfoService) Name() string {
	return "ipinfo.io"
}

// GetGeoInfo 使用 ipinfo.io 服务检索给定 IP 地址的地理位置信息。
func (s *IPInfoService) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://ipinfo.io"
	}
	apiURL := fmt.Sprintf("%s/%s/json", base, ip.String())

	apiResp, err := fetchGeoJSON[ipInfoResponse](s.Client, s.Name(), apiURL)
	if err != nil {
		return nil, err
	}

	latitude, longitude := parseIPInfoCoordinates(apiResp.Loc)
	return &GeoInfo{
		ISOCode:   apiResp.Country,
		Name:      formatIPInfoLocation(*apiResp),
		Latitude:  latitude,
		Longitude: longitude,
	}, nil
}

// UpdateDatabase 对于 ipinfo.io 是一个空操作，因为它是一个 Web 服务。
func (s *IPInfoService) UpdateDatabase() error {
	return nil
}

// Close 对于 ipinfo.io 是一个空操作，因为没有需要关闭的持久连接。
func (s *IPInfoService) Close() error {
	return nil
}

func parseIPInfoCoordinates(value string) (*float64, *float64) {
	parts := strings.Split(strings.TrimSpace(value), ",")
	if len(parts) != isoCountryCodeLength {
		return nil, nil
	}

	latitudeValue, latErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	longitudeValue, lonErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if latErr != nil || lonErr != nil {
		return nil, nil
	}

	return float64Pointer(latitudeValue), float64Pointer(longitudeValue)
}

func formatIPInfoLocation(resp ipInfoResponse) string {
	parts := make([]string, 0, 3) //nolint:mnd // 3 parts: city, region, country
	if city := strings.TrimSpace(resp.City); city != "" {
		parts = append(parts, city)
	}
	if region := strings.TrimSpace(resp.Region); region != "" {
		parts = append(parts, region)
	}
	if country := strings.TrimSpace(resp.Country); country != "" {
		parts = append(parts, country)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}
