// Copyright (c) OpenFlare contributors.
// SPDX-License-Identifier: AGPL-3.0-only

// The standalone Go HTTP/2 wire probe is kept in testdata so it is not part
// of the product's Go packages or the adjacent C disk-pressure test fixture.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"time"
)

type observation struct {
	conn   net.Conn
	reused bool
}

func get(client *http.Client, host, path string) (observation, error) {
	var seen observation
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+host+path, nil)
	if err != nil {
		return seen, err
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { seen = observation{info.Conn, info.Reused} },
	}))
	resp, err := client.Do(req)
	if err != nil {
		return seen, err
	}
	defer resp.Body.Close() // test fixture: no persistent state after this request
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return seen, err
	}
	if resp.ProtoMajor != 2 || resp.StatusCode != 200 || string(body) != "http2-fixture /test" {
		return seen, fmt.Errorf("GET %s: protocol=%s status=%s body=%q", path, resp.Proto, resp.Status, body)
	}
	return seen, nil
}

func slowProgress(client *http.Client, host string, first net.Conn) error {
	reader, writer := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/progress", reader)
	if err != nil {
		return err
	}
	req.ContentLength = 3
	var seen observation
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { seen = observation{info.Conn, info.Reused} },
	}))
	done := make(chan error, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			done <- err
			return
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			done <- err
			return
		}
		var result struct {
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			done <- err
			return
		}
		want := sha256.Sum256([]byte{0, 1, 2})
		if resp.StatusCode != 200 || result.Bytes != 3 || result.SHA256 != fmt.Sprintf("%x", want) {
			done <- fmt.Errorf("slow upload invalid result: %s %s", resp.Status, data)
			return
		}
		done <- nil
	}()
	for n := byte(0); n < 3; n++ {
		if _, err := writer.Write([]byte{n}); err != nil {
			writer.CloseWithError(err)
			return err
		}
		if n < 2 {
			time.Sleep(13 * time.Second)
		}
	}
	_ = writer.Close()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-time.After(8 * time.Second):
		return fmt.Errorf("slow progressive upload did not finish")
	}
	if seen.conn != first || !seen.reused {
		return fmt.Errorf("progressive upload did not share the stalled stream's HTTP/2 connection")
	}
	return nil
}

func run(client *http.Client, host string, wait time.Duration) error {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+host+"/stall-download", nil)
	if err != nil {
		return err
	}
	var stalled observation
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { stalled = observation{info.Conn, info.Reused} },
	}))
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("large response header: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ProtoMajor != 2 || stalled.conn == nil {
		return fmt.Errorf("expected stalled HTTP/2 response: protocol=%s status=%s", resp.Proto, resp.Status)
	}
	started := time.Now()
	time.Sleep(2 * time.Second)
	sibling, err := get(client, host, "/test")
	if err != nil {
		return fmt.Errorf("sibling while response stalled: %w", err)
	}
	if sibling.conn != stalled.conn || !sibling.reused {
		return fmt.Errorf("sibling did not reuse the still-stalled HTTP/2 connection")
	}
	if err := slowProgress(client, host, stalled.conn); err != nil {
		return fmt.Errorf("progressive upload during response stall: %w", err)
	}
	if left := wait - time.Since(started); left > 0 {
		time.Sleep(left)
	}
	_, readErr := io.Copy(io.Discard, resp.Body)
	if readErr == nil {
		return fmt.Errorf("stalled response completed without stream timeout")
	}
	if time.Since(started) < 50*time.Second {
		return fmt.Errorf("stalled response reset too early: %s", readErr)
	}
	after, err := get(client, host, "/test")
	if err != nil {
		return fmt.Errorf("GET after stalled response reset: %w", err)
	}
	if after.conn != stalled.conn || !after.reused {
		return fmt.Errorf("connection not retained after stream timeout")
	}
	fmt.Printf("PASS HTTP/2 blocked response reset: %v; sibling, slow upload and later GET reuse the same connection\n", readErr)
	return nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:443", "isolated Edge TLS listener")
	host := flag.String("host", "h2-stream.edge.test", "TLS SNI and HTTP authority")
	cert := flag.String("ca-cert", "", "temporary local certificate PEM")
	wait := flag.Duration("wait", 65*time.Second, "bounded response flow-control stall")
	flag.Parse()
	if *cert == "" {
		panic("--ca-cert is required")
	}
	pem, err := os.ReadFile(*cert)
	if err != nil {
		panic(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		panic("invalid PEM certificate")
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, *addr)
		},
		TLSClientConfig: &tls.Config{
			RootCAs: roots, ServerName: *host, NextProtos: []string{"h2"},
			MinVersion: tls.VersionTLS12,
		},
		ForceAttemptHTTP2:   true,
		MaxConnsPerHost:     1,
		MaxIdleConnsPerHost: 1,
	}
	defer tr.CloseIdleConnections()
	if err := run(&http.Client{Transport: tr}, *host, *wait); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
