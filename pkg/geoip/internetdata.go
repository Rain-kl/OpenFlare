// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"fmt"
	"net"
	"net/http"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

// InternetDataService resolves geographic information using the internetdata.io service.
type InternetDataService struct {
	Client  *http.Client
	BaseURL string
}

type internetDataResponse struct {
	Location struct {
		Country     string `json:"country"`
		CountryName string `json:"country_name"`
	} `json:"location"`
}

// NewInternetDataService 创建并返回一个 InternetDataService 的新实例。
func NewInternetDataService() (*InternetDataService, error) {
	return &InternetDataService{
		Client:  httppool.NewClient(defaultWebGeoTimeout),
		BaseURL: "https://api.internetdata.io",
	}, nil
}

// Name 返回服务的名称。
func (s *InternetDataService) Name() string {
	return "internetdata.io"
}

// GetGeoInfo 使用 internetdata.io 服务检索给定 IP 地址的国家信息（无需 API key）。
func (s *InternetDataService) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://api.internetdata.io"
	}
	apiURL := fmt.Sprintf("%s/%s", base, ip.String())

	apiResp, err := fetchGeoJSON[internetDataResponse](s.Client, s.Name(), apiURL)
	if err != nil {
		return nil, err
	}
	if apiResp.Location.Country == "" {
		return nil, fmt.Errorf("internetdata.io returned empty geo info for ip: %s", ip.String())
	}

	return &GeoInfo{
		ISOCode: apiResp.Location.Country,
		Name:    apiResp.Location.CountryName,
	}, nil
}

// UpdateDatabase 对于 internetdata.io 是一个空操作，因为它是一个 Web 服务。
func (s *InternetDataService) UpdateDatabase() error {
	return nil
}

// Close 对于 internetdata.io 是一个空操作，因为没有需要关闭的持久连接。
func (s *InternetDataService) Close() error {
	return nil
}
