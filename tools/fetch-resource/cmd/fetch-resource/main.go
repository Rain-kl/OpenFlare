// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	fetchresource "github.com/Rain-kl/OpenFlare/tools/fetch-resource"
)

type kvList []string

func (k *kvList) String() string {
	return strings.Join(*k, ",")
}

func (k *kvList) Set(val string) error {
	if !strings.Contains(val, "=") {
		return fmt.Errorf("expected name=url, got %q", val)
	}
	*k = append(*k, val)
	return nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	default:
		return fallback
	}
}

func main() {
	defaultOutDir := envOrDefault("OPENFLARE_DATA_OUT_DIR", "")
	if defaultOutDir == "" {
		defaultOutDir = envOrDefault("NETINTEL_OUT_DIR", "")
	}
	if defaultOutDir == "" {
		defaultOutDir = envOrDefault("GEOIP_OUT_DIR", "dist/openflare-data")
	}

	var (
		outDir        = flag.String("out-dir", defaultOutDir, "Output directory (env: OPENFLARE_DATA_OUT_DIR)")
		baseURL       = flag.String("base-url", envOrDefault("OPENFLARE_DATA_BASE_URL", fetchresource.DefaultBaseURL), "Release download base URL")
		preset        = flag.String("preset", envOrDefault("OPENFLARE_DATA_PRESET", ""), "Asset preset: dns-geoip | edge-geoip | sapics | bgptools | netintel | netintel-sapics | all")
		geoIPSource   = flag.String("geoip-source", envOrDefault("NETINTEL_GEOIP_SOURCE", ""), "GeoIP source variant for netintel/all preset: fyralabs | sapics")
		userAgent     = flag.String("user-agent", envOrDefault("OPENFLARE_DATA_UA", fetchresource.DefaultUserAgent), "HTTP User-Agent header")
		writeManifest = flag.Bool("write-manifest", envBool("OPENFLARE_DATA_WRITE_MANIFEST", false), "Write manifest.json compatible with OpenFlare NetIntel")
		keepExisting  = flag.Bool("keep-existing", envBool("OPENFLARE_DATA_KEEP_EXISTING", false), "Keep existing non-empty local files if download fails")
		verify        = flag.Bool("verify", envBool("OPENFLARE_DATA_VERIFY_SHA256", true), "Verify SHA-256 checksums against SHA256SUMS")
		noVerify      = flag.Bool("no-verify", false, "Skip SHA-256 verification against SHA256SUMS")
		verifyMMDB    = flag.Bool("verify-mmdb", false, "Verify MMDB file header marker and minimum size")
		retries       = flag.Int("retries", fetchresource.DefaultRetries, "Retry count for transient HTTP failures (skipped on 403/429)")
		retryDelay    = flag.Duration("retry-delay", fetchresource.DefaultRetryDelay, "Delay between retries")
		timeout       = flag.Duration("timeout", fetchresource.DefaultHTTPTimeout, "HTTP request timeout")
		overrides     kvList
	)
	flag.Var(&overrides, "url-override", "Override download URL for one asset (name=url; repeatable)")
	flag.Parse()

	verifySHA := *verify && !*noVerify

	normalizedPreset := strings.ToLower(strings.TrimSpace(*preset))
	useSapicsOverride := strings.EqualFold(*geoIPSource, "sapics") || normalizedPreset == "sapics" || normalizedPreset == "netintel-sapics"
	urlOverrides := make(map[string]string)
	if v := strings.TrimSpace(os.Getenv("GEOIP_MMDB_URL")); v != "" {
		if useSapicsOverride {
			urlOverrides["sapics-country.mmdb"] = v
		} else {
			urlOverrides["GeoLite2-Country.mmdb"] = v
		}
	}
	if v := strings.TrimSpace(os.Getenv("GEOIP_CITY_MMDB_URL")); v != "" {
		urlOverrides["GeoLite2-City.mmdb"] = v
	}
	if v := strings.TrimSpace(os.Getenv("GEOIP_ASN_MMDB_URL")); v != "" {
		if useSapicsOverride {
			urlOverrides["sapics-asn.mmdb"] = v
		} else {
			urlOverrides["GeoLite2-ASN.mmdb"] = v
		}
	}
	for _, kv := range overrides {
		name, url, _ := strings.Cut(kv, "=")
		urlOverrides[strings.TrimSpace(name)] = strings.TrimSpace(url)
	}

	// Rely on per-request HTTP timeout on the client rather than cutting off multi-file batches prematurely.
	res, err := fetchresource.FetchAssets(context.Background(), fetchresource.BatchOptions{
		BaseURL:          *baseURL,
		OutDir:           *outDir,
		Preset:           *preset,
		GeoIPSource:      *geoIPSource,
		Assets:           flag.Args(),
		URLOverrides:     urlOverrides,
		UserAgent:        *userAgent,
		Timeout:          *timeout,
		Retries:          *retries,
		RetryDelay:       *retryDelay,
		VerifySHA256:     verifySHA,
		VerifyMMDB:       *verifyMMDB,
		WriteManifest:    *writeManifest,
		KeepExisting:     *keepExisting,
		AbortOnForbidden: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "[fetch-resource] ERROR: %v\n", err)
		os.Exit(1)
	}
	for _, item := range res.Updated {
		fmt.Printf("[fetch-resource] ready -> %s (%d bytes)\n", item.Path, item.SizeBytes)
	}
	for _, name := range res.Kept {
		fmt.Printf("[fetch-resource] kept existing -> %s\n", name)
	}
	for _, name := range res.Skipped {
		fmt.Printf("[fetch-resource] skipped fresh -> %s\n", name)
	}
	if res.Manifest != nil {
		fmt.Printf("[fetch-resource] manifest written -> %s/manifest.json\n", strings.TrimRight(*outDir, "/"))
	}
}
