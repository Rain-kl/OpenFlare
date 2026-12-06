// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"fmt"
	"net"
	"net/http"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

// GeoJSService resolves geographic information using the geojs.io service.
type GeoJSService struct {
	Client  *http.Client
	BaseURL string
}

type geoJSResponse struct {
	Country     string  `json:"country"`
	CountryCode string  `json:"country_code"`
	Latitude    float64 `json:"latitude,string"`
	Longitude   float64 `json:"longitude,string"`
}

// NewGeoJSService 创建并返回一个 GeoJSService 的新实例。
func NewGeoJSService() (*GeoJSService, error) {
	return &GeoJSService{
		Client:  httppool.NewClient(defaultWebGeoTimeout),
		BaseURL: "https://get.geojs.io",
	}, nil
}

// Name 返回服务的名称。
func (s *GeoJSService) Name() string {
	return "geojs.io"
}

// GetGeoInfo 使用 geojs.io 服务检索给定 IP 地址的地理位置信息。
func (s *GeoJSService) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://get.geojs.io"
	}
	apiURL := fmt.Sprintf("%s/v1/ip/geo/%s.json", base, ip.String())

	apiResp, err := fetchGeoJSON[geoJSResponse](s.Client, s.Name(), apiURL)
	if err != nil {
		return nil, err
	}
	if apiResp.CountryCode == "" {
		return nil, fmt.Errorf("geojs.io returned empty geo info for ip: %s", ip.String())
	}

	return &GeoInfo{
		ISOCode:   apiResp.CountryCode,
		Name:      apiResp.Country,
		Latitude:  float64Pointer(apiResp.Latitude),
		Longitude: float64Pointer(apiResp.Longitude),
	}, nil
}

// UpdateDatabase 对于 geojs.io 是一个空操作，因为它是一个 Web 服务。
func (s *GeoJSService) UpdateDatabase() error {
	return nil
}

// Close 对于 geojs.io 是一个空操作。
func (s *GeoJSService) Close() error {
	return nil
}
