// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"fmt"
	"net"
	"net/http"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

// IPAPIService resolves geographic information using the ip-api.com service.
type IPAPIService struct {
	Client  *http.Client
	BaseURL string
}

type ipAPIResponse struct {
	Status      string  `json:"status"`
	Message     string  `json:"message"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
}

// Name returns the provider identifier for the ip-api.com service.
func (s *IPAPIService) Name() string {
	return "ip-api.com"
}

// NewIPAPIService 创建并返回一个 IPAPIService 的新实例。
func NewIPAPIService() (*IPAPIService, error) {
	return &IPAPIService{
		Client:  httppool.NewClient(defaultWebGeoTimeout),
		BaseURL: "http://ip-api.com",
	}, nil
}

// GetGeoInfo 使用 ip-api.com 服务检索给定 IP 地址的地理位置信息。
func (s *IPAPIService) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	base := s.BaseURL
	if base == "" {
		base = "http://ip-api.com"
	}
	apiURL := fmt.Sprintf("%s/json/%s?fields=status,message,country,countryCode,lat,lon", base, ip.String())

	apiResp, err := fetchGeoJSON[ipAPIResponse](s.Client, s.Name(), apiURL)
	if err != nil {
		return nil, err
	}
	if apiResp.Status != "success" {
		return nil, fmt.Errorf("ip-api.com returned an error: %s", apiResp.Message)
	}

	return &GeoInfo{
		ISOCode:   apiResp.CountryCode,
		Name:      apiResp.Country,
		Latitude:  float64Pointer(apiResp.Lat),
		Longitude: float64Pointer(apiResp.Lon),
	}, nil
}

// UpdateDatabase 对于 ip-api.com 是一个空操作，因为它是一个 Web 服务。
func (s *IPAPIService) UpdateDatabase() error {
	return nil
}

// Close 对于 ip-api.com 是一个空操作，因为没有需要关闭的持久连接。
func (s *IPAPIService) Close() error {
	return nil
}
