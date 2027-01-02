// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fetchresource

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestDownloadFileVerifyAndRetryPolicy(t *testing.T) {
	payload := append(bytes.Repeat([]byte("a"), 1100), mmdbMetadataMarker...)
	expectedSHA := sha256Hex(payload)

	var transientCalls atomic.Int32
	var forbiddenCalls atomic.Int32
	var notFoundCalls atomic.Int32
	var redirectUAs []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mmdb":
			if transientCalls.Add(1) == 1 {
				http.Error(w, "temporary", http.StatusBadGateway)
				return
			}
			_, _ = w.Write(payload)
		case "/redirect":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			redirectUAs = append(redirectUAs, r.Header.Get("User-Agent"))
			_, _ = w.Write(payload)
		case "/forbidden":
			forbiddenCalls.Add(1)
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/missing":
			notFoundCalls.Add(1)
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "GeoLite2-Country.mmdb")
	res, err := DownloadFile(context.Background(), DownloadRequest{
		URL:            srv.URL + "/mmdb",
		Dest:           dest,
		ExpectedSHA256: expectedSHA,
		VerifyMMDB:     true,
		Retries:        1,
		RetryDelay:     time.Millisecond,
	})
	if err != nil {
		t.Fatalf("DownloadFile failed: %v", err)
	}
	if transientCalls.Load() != 2 {
		t.Fatalf("expected 1 retry (2 calls), got %d", transientCalls.Load())
	}
	if res.SHA256 != expectedSHA || res.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Redirect preserves User-Agent.
	if _, err := DownloadFile(context.Background(), DownloadRequest{
		URL:       srv.URL + "/redirect",
		Dest:      filepath.Join(dir, "redir.mmdb"),
		UserAgent: "CustomAgent/2.0",
	}); err != nil {
		t.Fatalf("redirect download failed: %v", err)
	}
	if !slices.Equal(redirectUAs, []string{"CustomAgent/2.0"}) {
		t.Fatalf("expected redirect UA preserved, got %v", redirectUAs)
	}

	// HTTP 403 must not retry and must satisfy IsHTTPForbiddenError.
	_, err = DownloadFile(context.Background(), DownloadRequest{
		URL:        srv.URL + "/forbidden",
		Dest:       filepath.Join(dir, "nope.mmdb"),
		Retries:    3,
		RetryDelay: time.Millisecond,
	})
	if !IsHTTPForbiddenError(err) {
		t.Fatalf("expected HTTP 403 error, got %v", err)
	}
	if forbiddenCalls.Load() != 1 {
		t.Fatalf("expected no retry on 403, got %d calls", forbiddenCalls.Load())
	}

	// HTTP 404 must not retry.
	_, err = DownloadFile(context.Background(), DownloadRequest{
		URL:        srv.URL + "/missing",
		Dest:       filepath.Join(dir, "missing.mmdb"),
		Retries:    3,
		RetryDelay: time.Millisecond,
	})
	if err == nil || notFoundCalls.Load() != 1 {
		t.Fatalf("expected single 404 attempt without retry, got err=%v calls=%d", err, notFoundCalls.Load())
	}

	// Oversized response must fail instead of silently truncating.
	_, err = DownloadFile(context.Background(), DownloadRequest{
		URL:      srv.URL + "/mmdb",
		Dest:     filepath.Join(dir, "oversized.mmdb"),
		MaxBytes: 100,
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds max size limit") {
		t.Fatalf("expected max size limit error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "oversized.mmdb")); !os.IsNotExist(statErr) {
		t.Fatalf("expected oversized destination file not to be created")
	}

	// SHA mismatch removes temp file and keeps existing file intact.
	_, err = DownloadFile(context.Background(), DownloadRequest{
		URL:            srv.URL + "/mmdb",
		Dest:           dest,
		ExpectedSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
		KeepExisting:   false,
	})
	if err == nil {
		t.Fatal("expected SHA mismatch error")
	}
	if _, statErr := os.Stat(dest + ".tmp"); !os.IsNotExist(statErr) {
		t.Fatalf("expected temp file removed on checksum failure")
	}

	// KeepExisting preserves destination and succeeds when upstream fails.
	kept, err := DownloadFile(context.Background(), DownloadRequest{
		URL:          srv.URL + "/forbidden",
		Dest:         dest,
		KeepExisting: true,
	})
	if err != nil || !kept.KeptExisting {
		t.Fatalf("expected kept existing result, got %+v err=%v", kept, err)
	}
}

func TestDownloadFileEnsureGzipAndVerify(t *testing.T) {
	plain := []byte("{\"CIDR\":\"1.1.1.0/24\",\"ASN\":13335}\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(plain)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "bgptools-table.jsonl.gz")
	if _, err := DownloadFile(context.Background(), DownloadRequest{
		URL:        srv.URL,
		Dest:       dest,
		EnsureGzip: true,
		VerifyGzip: true,
	}); err != nil {
		t.Fatalf("EnsureGzip failed: %v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read gzipped file: %v", err)
	}
	gzr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	defer func() { _ = gzr.Close() }()
	var out bytes.Buffer
	if _, err := out.ReadFrom(gzr); err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if !bytes.Equal(out.Bytes(), plain) {
		t.Fatalf("unexpected decompressed content: %q", out.String())
	}

	badBZ2 := filepath.Join(t.TempDir(), "bad.bz2")
	_ = os.WriteFile(badBZ2, []byte("not-bz2"), 0o600)
	if err := VerifyBzip2File(badBZ2); err == nil {
		t.Fatal("expected VerifyBzip2File failure on invalid bytes")
	}
}

func TestFetchAssetsChecksumsAndManifest(t *testing.T) {
	country := append(bytes.Repeat([]byte("c"), 1100), mmdbMetadataMarker...)
	asn := append(bytes.Repeat([]byte("a"), 1100), mmdbMetadataMarker...)
	checksums := sha256Hex(country) + "  sapics-country.mmdb\n" + sha256Hex(asn) + " *sapics-asn.mmdb\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(checksums))
		case "/sapics-country.mmdb":
			_, _ = w.Write(country)
		case "/sapics-asn.mmdb":
			_, _ = w.Write(asn)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	res, err := FetchAssets(context.Background(), BatchOptions{
		BaseURL:       srv.URL,
		OutDir:        dir,
		Preset:        "sapics",
		VerifySHA256:  true,
		VerifyMMDB:    true,
		WriteManifest: true,
	})
	if err != nil {
		t.Fatalf("FetchAssets failed: %v", err)
	}
	if len(res.Updated) != 2 {
		t.Fatalf("expected 2 updated files, got %d", len(res.Updated))
	}

	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse manifest.json: %v", err)
	}
	if m.GeoIPSource != "sapics" {
		t.Fatalf("expected geoip_source=sapics, got %q", m.GeoIPSource)
	}
	if len(m.Datasets) != 2 || m.Datasets["geoip_country"].Filename != "sapics-country.mmdb" {
		t.Fatalf("unexpected manifest datasets: %+v", m.Datasets)
	}

	// Reject path traversal.
	if _, err := FetchAssets(context.Background(), BatchOptions{
		BaseURL: srv.URL,
		OutDir:  dir,
		Assets:  []string{"../evil.mmdb"},
	}); err == nil {
		t.Fatal("expected traversal asset name error")
	}

	// Preserves existing manifest entries when subsequent run skips fresh files or keeps existing ones.
	existingEntry := ManifestEntry{
		Filename:      "bgptools-tags.txt",
		SourceURL:     srv.URL + "/bgptools-tags.txt",
		License:       licenseBGPTools,
		SHA256:        strings.Repeat("b", 64),
		SizeBytes:     42,
		FetchedAtUnix: 123,
	}
	m.Datasets["bgptools_tags"] = existingEntry
	if err := WriteManifestAtomic(dir, &m, DefaultFilePerm); err != nil {
		t.Fatalf("seed manifest: %v", err)
	}
	res2, err := FetchAssets(context.Background(), BatchOptions{
		BaseURL:       srv.URL,
		OutDir:        dir,
		Preset:        "sapics",
		VerifySHA256:  true,
		WriteManifest: true,
		MaxAge:        time.Hour,
	})
	if err != nil {
		t.Fatalf("second FetchAssets failed: %v", err)
	}
	if len(res2.Skipped) != 2 || len(res2.Updated) != 0 {
		t.Fatalf("expected 2 skipped and 0 updated, got %+v", res2)
	}
	after, _ := LoadManifest(dir)
	if after.Datasets["bgptools_tags"].SHA256 != existingEntry.SHA256 || len(after.Datasets) != 3 {
		t.Fatalf("expected existing manifest entries preserved, got %+v", after.Datasets)
	}

	// Wrapped SHA256SUMS error retains HTTP status details when missing file cannot fall back.
	noSumDir := t.TempDir()
	_, err = FetchAssets(context.Background(), BatchOptions{
		BaseURL:      srv.URL + "/no-sums",
		OutDir:       noSumDir,
		Preset:       "sapics",
		VerifySHA256: true,
		KeepExisting: true,
	})
	var statusErr *HTTPStatusError
	if err == nil || !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected wrapped 404 HTTPStatusError for missing SHA256SUMS, got %v", err)
	}
}

func TestVerifyMMDBFileTailWindow(t *testing.T) {
	dir := t.TempDir()

	valid := filepath.Join(dir, "valid.mmdb")
	validData := append(bytes.Repeat([]byte{0}, mmdbMetadataMaxBytes+512), mmdbMetadataMarker...)
	if err := os.WriteFile(valid, validData, 0o600); err != nil {
		t.Fatalf("write valid mmdb: %v", err)
	}
	if err := VerifyMMDBFile(valid); err != nil {
		t.Fatalf("expected valid MMDB tail marker to pass, got %v", err)
	}

	buried := filepath.Join(dir, "buried.mmdb")
	buriedData := append(append([]byte{}, mmdbMetadataMarker...), bytes.Repeat([]byte{0}, mmdbMetadataMaxBytes+512)...)
	if err := os.WriteFile(buried, buriedData, 0o600); err != nil {
		t.Fatalf("write buried mmdb: %v", err)
	}
	if err := VerifyMMDBFile(buried); err == nil {
		t.Fatal("expected marker beyond trailing 128 KiB window to fail")
	}
}
