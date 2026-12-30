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
	"strings"
	"time"
)

type observation struct {
	conn   net.Conn
	reused bool
}

func get(client *http.Client, host, path string) (observation, error) {
	return getExpect(client, host, path, "http2-fixture /test")
}

func getExpect(client *http.Client, host, path, want string) (observation, error) {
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
	if resp.ProtoMajor != 2 || resp.StatusCode != 200 || string(body) != want {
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

func slowDownload(client *http.Client, host string, first net.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/stall-download", nil)
	if err != nil {
		return err
	}
	var conn net.Conn
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { conn = info.Conn },
	}))
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if conn != first || resp.StatusCode != 200 || resp.ContentLength != 32<<20 {
		return fmt.Errorf("unexpected progressive download connection or response: %s", resp.Status)
	}
	// Keep returning credit for longer than the stalled stream's deadline.
	for remaining := resp.ContentLength; remaining > 0; {
		n, err := io.CopyN(io.Discard, resp.Body, 256<<10)
		if err != nil {
			return fmt.Errorf("progressive download interrupted: %w", err)
		}
		remaining -= n
		if remaining > 0 {
			time.Sleep(530 * time.Millisecond)
		}
	}
	return nil
}

func run(client *http.Client, host string, wait time.Duration, resets <-chan time.Time) error {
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
	localReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+host+"/local-waf-stall", nil)
	if err != nil {
		return err
	}
	localReq.Header.Set("User-Agent", "local-waf-stall")
	var localSeen observation
	localReq = localReq.WithContext(httptrace.WithClientTrace(localReq.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { localSeen = observation{info.Conn, info.Reused} },
	}))
	localResp, err := client.Do(localReq)
	if err != nil {
		return fmt.Errorf("local WAF response header: %w", err)
	}
	defer localResp.Body.Close()
	if localResp.StatusCode != 403 || localResp.ProtoMajor != 2 || localSeen.conn != stalled.conn || !localSeen.reused {
		return fmt.Errorf("expected stalled local HTTP/2 WAF response on same conn: protocol=%s status=%s reused=%v", localResp.Proto, localResp.Status, localSeen.reused)
	}
	started := time.Now()
	download := make(chan error, 1)
	go func() { download <- slowDownload(client, host, stalled.conn) }()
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
	// Reading either body would replenish its window. Observe both resets in
	// the HTTP/2 reader instead, even while sibling traffic runs.
	var elapsed time.Duration
	for i := 0; i < 2; i++ {
		select {
		case reset := <-resets:
			elapsed = reset.Sub(started)
			if elapsed < 50*time.Second || elapsed > wait {
				return fmt.Errorf("unexpected HTTP/2 CANCEL #%d at %s", i+1, elapsed)
			}
		case <-time.After(wait - time.Since(started)):
			return fmt.Errorf("expected 2 HTTP/2 CANCELs within %s, got %d", wait, i)
		}
	}
	_, readErr := io.Copy(io.Discard, resp.Body)
	if readErr == nil || !strings.Contains(readErr.Error(), "CANCEL") {
		return fmt.Errorf("expected CANCEL on stalled proxied stream, got %v", readErr)
	}
	_, localReadErr := io.Copy(io.Discard, localResp.Body)
	if localReadErr == nil || !strings.Contains(localReadErr.Error(), "CANCEL") {
		return fmt.Errorf("expected CANCEL on stalled local WAF stream, got %v", localReadErr)
	}
	after, err := get(client, host, "/test")
	if err != nil {
		return fmt.Errorf("GET after stalled response reset: %w", err)
	}
	if after.conn != stalled.conn || !after.reused {
		return fmt.Errorf("connection not retained after stream timeout")
	}
	if err := <-download; err != nil {
		return err
	}
	fmt.Printf("PASS HTTP/2 CANCEL after %s, sibling GET, slow upload, slow download and later GET reused one connection\n", elapsed)
	return nil
}

// A timeout in the probe is a failure, never a server reset.
func checkPreface(addr string, cfg *tls.Config, wait time.Duration, partial bool) error {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	if conn.ConnectionState().NegotiatedProtocol != "h2" {
		return fmt.Errorf("expected h2 ALPN")
	}
	started := time.Now()
	if err := conn.SetReadDeadline(started.Add(wait)); err != nil {
		return err
	}
	if partial {
		// Complete the magic string, then stop partway through the first SETTINGS.
		if _, err := conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x06\x04\x00\x00\x00\x00\x00\x00")); err != nil {
			return err
		}
	}
	// Consume server SETTINGS while waiting for Edge to close.
	_, err = io.Copy(io.Discard, conn)
	if err != nil || time.Since(started) < 50*time.Second {
		return fmt.Errorf("expected server to close before %s, elapsed %s, error %v", wait, time.Since(started), err)
	}
	return nil
}

func checkIdleLoginUpload(client *http.Client, host, prefix string, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), wait+10*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/.openflare/site-auth", reader)
	if err != nil {
		return err
	}
	req.ContentLength = 100
	var uploadConn net.Conn
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { uploadConn = info.Conn },
	}))
	started := time.Now()
	done := make(chan error, 1)
	go func() {
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			elapsed := time.Since(started)
			if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusRequestTimeout || elapsed < 50*time.Second || elapsed > wait+5*time.Second {
				err = fmt.Errorf("unexpected response %s after %s", resp.Status, elapsed)
			}
		}
		done <- err
	}()
	if prefix != "" {
		// Keep the pipe reader directly closable by net/http on an early 408.
		if _, err := io.WriteString(writer, prefix); err != nil {
			return err
		}
	}
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		after, err := getExpect(client, host, "/.openflare/site-auth", "<form>fixture sign-in </form>")
		if err != nil {
			return err
		}
		if after.conn != uploadConn || !after.reused {
			return fmt.Errorf("HTTP/2 connection was lost after the 408")
		}
		fmt.Printf("PASS HTTP/2 pre-upstream 408 and connection reuse after %s (%d upload bytes)\n", time.Since(started), len(prefix))
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:443", "isolated Edge TLS listener")
	host := flag.String("host", "h2-stream.edge.test", "TLS SNI and HTTP authority")
	authHost := flag.String("auth-host", "", "site-auth host for pre-upstream upload deadline probe")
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
	resets := make(chan time.Time, 4)
	tr := &http.Transport{
		HTTP2: &http.HTTP2Config{CountError: func(kind string) {
			if kind == "recv_rststream_CANCEL" {
				select {
				case resets <- time.Now():
				default:
				}
			}
		}},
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
	client := &http.Client{Transport: tr}
	if os.Getenv("OPENFLARE_H2_READ_DEADLINES") == "1" {
		if *authHost == "" {
			panic("--auth-host is required when OPENFLARE_H2_READ_DEADLINES=1")
		}
		preface, settings := make(chan error, 1), make(chan error, 1)
		uploadZero, uploadOne := make(chan error, 1), make(chan error, 1)
		cfg := tr.TLSClientConfig.Clone()
		go func() { preface <- checkPreface(*addr, cfg, *wait, false) }()
		go func() { settings <- checkPreface(*addr, cfg, *wait, true) }()
		go func() { uploadZero <- checkIdleLoginUpload(client, *authHost, "", *wait) }()
		go func() { uploadOne <- checkIdleLoginUpload(client, *authHost, "x", *wait) }()
		prefaceErr, settingsErr := <-preface, <-settings
		uploadZeroErr, uploadOneErr := <-uploadZero, <-uploadOne
		if prefaceErr != nil || settingsErr != nil || uploadZeroErr != nil || uploadOneErr != nil {
			fmt.Fprintf(os.Stderr, "H2 preface: %v, SETTINGS: %v, login-0B: %v, login-1B: %v\n", prefaceErr, settingsErr, uploadZeroErr, uploadOneErr)
			os.Exit(1)
		}
		fmt.Println("PASS HTTP/2 preface and pre-upstream body deadlines")
		return
	}
	if err := run(client, *host, *wait, resets); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
