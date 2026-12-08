// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeProvider struct {
	calls int
}

func (f *fakeProvider) Name() string {
	return "fake"
}

func (f *fakeProvider) GetGeoInfo(ip net.IP) (*GeoInfo, error) {
	f.calls++
	return &GeoInfo{
		ISOCode: "CN",
		Name:    "China",
	}, nil
}

func (f *fakeProvider) UpdateDatabase() error {
	return nil
}

func (f *fakeProvider) Close() error {
	return nil
}

func TestGetGeoInfoCachesByProviderAndIP(t *testing.T) {
	originalProvider := CurrentProvider
	geoCache.Flush()
	fake := &fakeProvider{}
	CurrentProvider = fake
	defer func() {
		CurrentProvider = originalProvider
	}()

	ip := net.ParseIP("8.8.8.8")
	record, err := GetGeoInfo(ip)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if record == nil || record.ISOCode != "CN" {
		t.Fatalf("expected cached record, got %#v", record)
	}

	_, err = GetGeoInfo(ip)
	if err != nil {
		t.Fatalf("expected nil error on second call, got %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("expected provider to be called once, got %d", fake.calls)
	}
}

func TestUnicodeEmoji(t *testing.T) {
	emoji := GetRegionUnicodeEmoji("CN")
	if emoji != "🇨🇳" {
		t.Errorf("expected emoji for CN, got %s", emoji)
	}
}

func TestIsValidProvider(t *testing.T) {
	cases := map[string]bool{
		"disabled":     true,
		"mmdb":         true,
		"ip-api":       true,
		"geojs":        true,
		"ipinfo":       true,
		"internetdata": true,
		"ip2location":  true,
		"unknown":      false,
	}

	for provider, want := range cases {
		if got := IsValidProvider(provider); got != want {
			t.Fatalf("provider %s validity mismatch: want %v, got %v", provider, want, got)
		}
	}
}

func TestLookupGeoInfoWithProviderUsesTemporaryProvider(t *testing.T) {
	previousFactory := providerFactory
	providerFactory = func(provider string) (Service, error) {
		return &fakeProvider{}, nil
	}
	defer func() {
		providerFactory = previousFactory
	}()

	info, err := LookupGeoInfoWithProvider("ipinfo", net.ParseIP("8.8.8.8"))
	if err != nil {
		t.Fatalf("expected lookup to succeed, got %v", err)
	}
	if info == nil || info.ISOCode != "CN" || info.Name != "China" {
		t.Fatalf("unexpected geo info: %#v", info)
	}
}

func TestWebGeoProviders(t *testing.T) {
	ip := net.ParseIP("8.8.8.8")

	t.Run("geojs", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"country":"United States","country_code":"US","latitude":"37.751","longitude":"-97.822"}`))
		}))
		defer srv.Close()

		svc := &GeoJSService{Client: srv.Client(), BaseURL: srv.URL}
		info, err := svc.GetGeoInfo(ip)
		if err != nil {
			t.Fatalf("GetGeoInfo() error = %v", err)
		}
		if info.ISOCode != "US" || info.Latitude == nil || *info.Latitude != 37.751 {
			t.Fatalf("unexpected geojs info: %#v", info)
		}
	})

	t.Run("ip-api non-200 fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		svc := &IPAPIService{Client: srv.Client(), BaseURL: srv.URL}
		if _, err := svc.GetGeoInfo(ip); err == nil {
			t.Fatal("expected error for HTTP 429")
		}
	})

	t.Run("internetdata country", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/8.8.8.8" {
				t.Errorf("path = %q, want /8.8.8.8", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"ip":"8.8.8.8","location":{"country":"US","country_name":"United States"},"asn":{"asn":15169,"name":"Google LLC"}}`))
		}))
		defer srv.Close()

		svc := &InternetDataService{Client: srv.Client(), BaseURL: srv.URL}
		info, err := svc.GetGeoInfo(ip)
		if err != nil {
			t.Fatalf("GetGeoInfo() error = %v", err)
		}
		if info.ISOCode != "US" || info.Name != "United States" || info.Latitude != nil {
			t.Fatalf("unexpected internetdata info: %#v", info)
		}
	})

	t.Run("internetdata non-200 fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		svc := &InternetDataService{Client: srv.Client(), BaseURL: srv.URL}
		if _, err := svc.GetGeoInfo(ip); err == nil {
			t.Fatal("expected error for HTTP 429")
		}
	})

	t.Run("ipinfo coordinates", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"city":"Mountain View","region":"California","country":"US","loc":"37.4056,-122.0775"}`))
		}))
		defer srv.Close()

		svc := &IPInfoService{Client: srv.Client(), BaseURL: srv.URL}
		info, err := svc.GetGeoInfo(ip)
		if err != nil {
			t.Fatalf("GetGeoInfo() error = %v", err)
		}
		if info.ISOCode != "US" || info.Name != "Mountain View, California, US" || info.Longitude == nil || *info.Longitude != -122.0775 {
			t.Fatalf("unexpected ipinfo info: %#v", info)
		}
	})
}
