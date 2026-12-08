// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIP2LocationService(t *testing.T) {
	ip := net.ParseIP("8.8.8.8")

	t.Run("full response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" || r.URL.Query().Get("ip") != "8.8.8.8" {
				t.Errorf("request = %q, want /?ip=8.8.8.8", r.URL.String())
			}
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
				t.Errorf("keyless lookup must not send a key: %q", r.URL.String())
			}
			_, _ = w.Write([]byte(`{"ip":"8.8.8.8","country_code":"US","country_name":"United States of America","region_name":"California","city_name":"Mountain View","latitude":37.38605,"longitude":-122.08385,"zip_code":"94043","time_zone":"-08:00","asn":"15169","as":"Google LLC","is_proxy":false,"message":"Limit to 1,000 queries per day."}`))
		}))
		defer srv.Close()

		svc := &IP2LocationService{Client: srv.Client(), BaseURL: srv.URL}
		info, err := svc.GetGeoInfo(ip)
		if err != nil {
			t.Fatalf("GetGeoInfo() error = %v", err)
		}
		if info.ISOCode != "US" || info.Name != "Mountain View, California, United States of America" {
			t.Fatalf("unexpected ip2location info: %#v", info)
		}
		if info.Latitude == nil || *info.Latitude != 37.38605 || info.Longitude == nil || *info.Longitude != -122.08385 {
			t.Fatalf("unexpected coordinates: %#v", info)
		}
	})

	t.Run("IPv6 address is escaped into the query", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("ip"); got != "2001:4860:4860::8888" {
				t.Errorf("ip query = %q, want 2001:4860:4860::8888", got)
			}
			_, _ = w.Write([]byte(`{"country_code":"US","country_name":"United States of America"}`))
		}))
		defer srv.Close()

		svc := &IP2LocationService{Client: srv.Client(), BaseURL: srv.URL}
		info, err := svc.GetGeoInfo(net.ParseIP("2001:4860:4860::8888"))
		if err != nil {
			t.Fatalf("GetGeoInfo() error = %v", err)
		}
		if info.ISOCode != "US" || info.Latitude != nil || info.Longitude != nil {
			t.Fatalf("unexpected ip2location info: %#v", info)
		}
	})

	t.Run("city state does not repeat its name", func(t *testing.T) {
		got := formatIP2LocationName(ip2LocationResponse{
			CountryName: strPtr("Singapore"),
			RegionName:  strPtr("Singapore"),
			CityName:    strPtr("Singapore"),
		})
		if got != "Singapore" {
			t.Fatalf("formatIP2LocationName() = %q, want Singapore", got)
		}
	})

	t.Run("null fields for a private address fail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ip":"10.0.0.1","country_code":null,"country_name":null,"region_name":null,"city_name":null,"latitude":null,"longitude":null,"is_proxy":false}`))
		}))
		defer srv.Close()

		svc := &IP2LocationService{Client: srv.Client(), BaseURL: srv.URL}
		if _, err := svc.GetGeoInfo(net.ParseIP("10.0.0.1")); err == nil {
			t.Fatal("expected error when country_code is null")
		}
	})

	for name, status := range map[string]int{
		"daily quota (429)":  http.StatusTooManyRequests,
		"invalid IP (400)":   http.StatusBadRequest,
		"invalid key (401)":  http.StatusUnauthorized,
		"server error (500)": http.StatusInternalServerError,
	} {
		t.Run("non-200 fails: "+name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"error_code":10007,"error_message":"Daily quota exceeded"}}`))
			}))
			defer srv.Close()

			svc := &IP2LocationService{Client: srv.Client(), BaseURL: srv.URL}
			if _, err := svc.GetGeoInfo(ip); err == nil {
				t.Fatalf("expected error for HTTP %d", status)
			}
		})
	}
}

func TestNewProviderIP2Location(t *testing.T) {
	svc, err := newProvider(ProviderIP2Location)
	if err != nil {
		t.Fatalf("newProvider(%q) error = %v", ProviderIP2Location, err)
	}
	if svc.Name() != "ip2location.io" {
		t.Fatalf("Name() = %q, want ip2location.io", svc.Name())
	}
	if err := svc.UpdateDatabase(); err != nil {
		t.Fatalf("UpdateDatabase() error = %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func strPtr(value string) *string {
	return &value
}
