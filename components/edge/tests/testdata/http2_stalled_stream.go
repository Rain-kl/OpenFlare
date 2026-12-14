// Copyright (c) OpenFlare contributors.
// SPDX-License-Identifier: AGPL-3.0-only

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
	"sync"
	"time"
)

type result struct {
	HTTP2Negotiated              bool   `json:"http2_negotiated"`
	ReadinessWaitSeconds         int    `json:"readiness_wait_seconds"`
	RequestBodyWaitSeconds       int    `json:"request_body_wait_seconds"`
	ReadinessStallSurvived       bool   `json:"readiness_stall_survived"`
	ReadinessTimeoutDetected     bool   `json:"readiness_timeout_detected"`
	RequestBodyStallSurvived     bool   `json:"request_body_stall_survived"`
	RequestSiblingReused         bool   `json:"request_sibling_reused"`
	RequestSiblingSameConn       bool   `json:"request_sibling_same_connection"`
	RequestResetReleased         bool   `json:"request_reset_released"`
	RequestAfterResetReused      bool   `json:"request_after_reset_reused"`
	RequestAfterResetSameConn    bool   `json:"request_after_reset_same_connection"`
	ResponseBodyStallSurvived    bool   `json:"response_body_stall_survived"`
	ResponseSiblingReused        bool   `json:"response_sibling_reused"`
	ResponseSiblingSameConn      bool   `json:"response_sibling_same_connection"`
	ResponseResetReleased        bool   `json:"response_reset_released"`
	ResponseAfterResetReused     bool   `json:"response_after_reset_reused"`
	ResponseAfterResetSameConn   bool   `json:"response_after_reset_same_connection"`
	BodyReadTimeoutDetected      bool   `json:"body_read_timeout_detected"`
	RequestBodyProgressPassed    bool   `json:"request_body_progress_passed"`
	ResponseWriteTimeoutDetected bool   `json:"response_write_timeout_detected"`
	ResponseBodyReadError        string `json:"response_body_read_error,omitempty"`
	ResponseSiblingError         string `json:"response_sibling_error,omitempty"`
	ResponseAfterResetError      string `json:"response_after_reset_error,omitempty"`
	Details                      string `json:"details,omitempty"`
}

type pausableConn struct {
	net.Conn
	mu    sync.RWMutex
	pause <-chan struct{}
}

func (c *pausableConn) SetPause(gate <-chan struct{}) {
	c.mu.Lock()
	c.pause = gate
	c.mu.Unlock()
}

func (c *pausableConn) Write(p []byte) (int, error) {
	c.mu.RLock()
	pause := c.pause
	c.mu.RUnlock()
	if pause != nil {
		<-pause
	}
	return c.Conn.Write(p)
}

func newTransport(host, addr string, roots *x509.CertPool, gate <-chan struct{}, ready chan<- struct{}) *http.Transport {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	tlsConfig := &tls.Config{
		ServerName: host,
		RootCAs:    roots,
		NextProtos: []string{"h2"},
		MinVersion: tls.VersionTLS12,
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			raw, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			pausable := &pausableConn{Conn: raw}
			cfg := tlsConfig.Clone()
			conn := tls.Client(pausable, cfg)
			if err := conn.HandshakeContext(ctx); err != nil {
				raw.Close()
				return nil, err
			}
			if conn.ConnectionState().NegotiatedProtocol != "h2" {
				raw.Close()
				return nil, fmt.Errorf("TLS ALPN selected %q, want h2", conn.ConnectionState().NegotiatedProtocol)
			}
			if gate != nil {
				pausable.SetPause(gate)
			}
			if ready != nil {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
			return conn, nil
		},
		TLSClientConfig:     tlsConfig,
		ForceAttemptHTTP2:   true,
		MaxConnsPerHost:     1,
		MaxIdleConns:        1,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     20 * time.Second,
	}
}

func main() {
	host := flag.String("host", "h2-stream.edge.test", "TLS SNI and HTTP authority")
	addr := flag.String("addr", "127.0.0.1:443", "Edge TLS listener address")
	caCert := flag.String("ca-cert", "", "PEM certificate for the isolated local Edge TLS endpoint")
	wait := flag.Duration("wait", 65*time.Second, "wait for handshake/response stream deadlines")
	requestWait := flag.Duration("request-wait", 30*time.Second, "wait for the request-body read deadline")
	flag.Parse()
	if *caCert == "" {
		fmt.Fprintln(os.Stderr, "--ca-cert is required")
		os.Exit(2)
	}
	certificatePEM, err := os.ReadFile(*caCert)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read local TLS certificate: %v\n", err)
		os.Exit(2)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificatePEM) {
		fmt.Fprintln(os.Stderr, "local TLS certificate is not valid PEM")
		os.Exit(2)
	}

	out := result{ReadinessWaitSeconds: int(wait.Seconds()), RequestBodyWaitSeconds: int(requestWait.Seconds())}
	readinessStalled, readinessTimeout, err := checkReadiness(*host, *addr, roots, *wait)
	if err != nil {
		out.Details = "readiness probe: " + err.Error()
		write(out)
		os.Exit(2)
	}
	out.ReadinessStallSurvived = readinessStalled
	out.ReadinessTimeoutDetected = readinessTimeout
	out.HTTP2Negotiated = true

	requestTransport := newTransport(*host, *addr, roots, nil, nil)
	requestClient := &http.Client{Transport: requestTransport}
	defer requestTransport.CloseIdleConnections()

	requestResult, err := checkRequestBodyStall(requestClient, *host, *requestWait)
	if err != nil {
		out.Details = "request-body probe: " + err.Error()
		write(out)
		os.Exit(2)
	}
	out.RequestBodyStallSurvived = requestResult.stallSurvived
	out.RequestSiblingReused = requestResult.siblingReused
	out.RequestSiblingSameConn = requestResult.siblingSameConn
	out.RequestResetReleased = requestResult.resetReleased
	out.RequestAfterResetReused = requestResult.afterResetReused
	out.RequestAfterResetSameConn = requestResult.afterResetSameConn
	out.BodyReadTimeoutDetected = requestResult.timeoutDetected
	if err := checkSlowBodyProgress(requestClient, *host, 13*time.Second); err != nil {
		out.Details = "request-body progress probe: " + err.Error()
		write(out)
		os.Exit(2)
	}
	out.RequestBodyProgressPassed = true

	responseResult, err := checkResponseBodyStall(requestClient, *host, *wait)
	if err != nil {
		out.Details = "response-body probe: " + err.Error()
		write(out)
		os.Exit(2)
	}
	out.ResponseBodyStallSurvived = responseResult.stallSurvived
	out.ResponseSiblingReused = responseResult.siblingReused
	out.ResponseSiblingSameConn = responseResult.siblingSameConn
	out.ResponseResetReleased = responseResult.resetReleased
	out.ResponseAfterResetReused = responseResult.afterResetReused
	out.ResponseAfterResetSameConn = responseResult.afterResetSameConn
	out.ResponseWriteTimeoutDetected = responseResult.timeoutDetected
	out.ResponseBodyReadError = responseResult.responseReadError
	out.ResponseSiblingError = responseResult.siblingError
	out.ResponseAfterResetError = responseResult.afterResetError

	if err := validate(out); err != nil {
		out.Details = err.Error()
		write(out)
		os.Exit(1)
	}
	out.Details = "all HTTP/2 stream deadlines and connection recovery checks passed"
	write(out)
}

func validate(out result) error {
	checks := []struct {
		ok   bool
		name string
	}{
		{out.HTTP2Negotiated, "TLS ALPN negotiated h2"},
		{out.ReadinessTimeoutDetected && !out.ReadinessStallSurvived, "H2 preface deadline"},
		{out.BodyReadTimeoutDetected && !out.RequestBodyStallSurvived, "request body deadline"},
		{out.RequestResetReleased, "request stream reset"},
		{out.RequestSiblingReused && out.RequestSiblingSameConn, "request sibling multiplexing"},
		{out.RequestAfterResetReused && out.RequestAfterResetSameConn, "request after reset connection reuse"},
		{out.RequestBodyProgressPassed, "progressive request body"},
		{out.ResponseWriteTimeoutDetected && !out.ResponseBodyStallSurvived, "response write deadline"},
		{out.ResponseResetReleased, "response stream reset"},
		{out.ResponseSiblingReused && out.ResponseSiblingSameConn, "response sibling multiplexing"},
		{out.ResponseAfterResetReused && out.ResponseAfterResetSameConn, "response after reset connection reuse"},
		{out.ResponseBodyReadError != "" && out.ResponseBodyReadError != "EOF", "response RST_STREAM was observed"},
		{out.ResponseSiblingError == "", "response sibling returned no error"},
		{out.ResponseAfterResetError == "", "response after reset returned no error"},
	}
	var failures []string
	for _, check := range checks {
		if !check.ok {
			failures = append(failures, check.name)
		}
	}
	if len(failures) != 0 {
		return fmt.Errorf("HTTP/2 acceptance failed: %s", strings.Join(failures, "; "))
	}
	return nil
}

type streamResult struct {
	stallSurvived      bool
	siblingReused      bool
	siblingSameConn    bool
	resetReleased      bool
	afterResetReused   bool
	afterResetSameConn bool
	timeoutDetected    bool
	responseReadError  string
	siblingError       string
	afterResetError    string
}

func checkReadiness(host, addr string, roots *x509.CertPool, wait time.Duration) (bool, bool, error) {
	gate := make(chan struct{})
	ready := make(chan struct{}, 1)
	transport := newTransport(host, addr, roots, gate, ready)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	done := make(chan error, 1)
	go func() {
		resp, err := client.Get("https://" + host + "/test")
		if err != nil {
			done <- err
			return
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
			done <- fmt.Errorf("GET returned %s over %s", resp.Status, resp.Proto)
			return
		}
		done <- nil
	}()
	select {
	case <-ready:
	case err := <-done:
		close(gate)
		return false, false, fmt.Errorf("TLS/ALPN setup failed before H2 preface stall: %w", err)
	case <-time.After(5 * time.Second):
		close(gate)
		return false, false, fmt.Errorf("TLS handshake was not observed within 5s")
	}
	stallStarted := time.Now()
	select {
	case err := <-done:
		close(gate)
		return false, false, fmt.Errorf("request ended before the H2 preface stall: %v", err)
	case <-time.After(wait):
	}
	close(gate)
	select {
	case err := <-done:
		elapsed := time.Since(stallStarted)
		if err == nil {
			return true, false, nil
		}
		if elapsed < wait-10*time.Second {
			return false, false, fmt.Errorf("H2 connection closed before its handshake deadline (%s): %w", elapsed, err)
		}
		return false, true, nil
	case <-time.After(5 * time.Second):
		return false, false, fmt.Errorf("GET did not complete after releasing the HTTP/2 preface")
	}
}

func checkRequestBodyStall(client *http.Client, host string, requestWait time.Duration) (streamResult, error) {
	var out streamResult
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	headersWritten := make(chan struct{})
	firstConnCh := make(chan net.Conn, 1)
	var headersOnce sync.Once
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			select {
			case firstConnCh <- info.Conn:
			default:
			}
		},
		WroteHeaders: func() { headersOnce.Do(func() { close(headersWritten) }) },
	}
	req, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(ctx, trace),
		http.MethodPost,
		"https://"+host+"/stall",
		reader,
	)
	if err != nil {
		return out, err
	}
	req.ContentLength = 100
	firstDone := make(chan error, 1)
	go func() {
		resp, requestErr := client.Do(req)
		if requestErr == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			requestErr = fmt.Errorf("stalled POST unexpectedly returned %s", resp.Status)
		}
		firstDone <- requestErr
	}()
	select {
	case <-headersWritten:
	case err := <-firstDone:
		return out, fmt.Errorf("POST ended before body stall: %w", err)
	case <-time.After(5 * time.Second):
		return out, fmt.Errorf("POST headers were not written within 5s")
	}
	var firstConn net.Conn
	select {
	case firstConn = <-firstConnCh:
	case <-time.After(2 * time.Second):
		return out, fmt.Errorf("no connection recorded for stalled POST")
	}
	stallStarted := time.Now()
	firstFinished := false
	select {
	case err := <-firstDone:
		firstFinished = true
		elapsed := time.Since(stallStarted)
		if elapsed < requestWait-10*time.Second || !strings.Contains(err.Error(), "408 Request Timeout") {
			return out, fmt.Errorf("stalled POST ended without the expected 408 read timeout after %s: %w", elapsed, err)
		}
		out.timeoutDetected = true
		out.resetReleased = true
	case <-time.After(requestWait):
		out.stallSurvived = true
	}
	_ = writer.CloseWithError(context.Canceled)
	secondConn, reused, proto, status, body, err := get(client, host, "/test")
	if err != nil {
		return out, fmt.Errorf("sibling GET failed: %w", err)
	}
	out.siblingReused = reused
	out.siblingSameConn = secondConn == firstConn
	if proto != "HTTP/2.0" || status != http.StatusOK || body != "http2-fixture /test" {
		return out, fmt.Errorf("sibling GET unexpected: proto=%s status=%d body=%q", proto, status, body)
	}
	if !firstFinished {
		cancel()
		select {
		case <-firstDone:
			out.resetReleased = true
		case <-time.After(5 * time.Second):
			return out, fmt.Errorf("client RST_STREAM did not release stalled POST")
		}
	}
	thirdConn, reused, proto, status, body, err := get(client, host, "/test")
	if err != nil {
		return out, fmt.Errorf("GET after POST reset failed: %w", err)
	}
	out.afterResetReused = reused
	out.afterResetSameConn = thirdConn == firstConn
	if proto != "HTTP/2.0" || status != http.StatusOK || body != "http2-fixture /test" {
		return out, fmt.Errorf("post-reset GET unexpected: proto=%s status=%d body=%q", proto, status, body)
	}
	return out, nil
}

func checkSlowBodyProgress(client *http.Client, host string, gap time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	var reused bool
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		reused = info.Reused
	}}
	req, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(ctx, trace),
		http.MethodPost,
		"https://"+host+"/progress",
		reader,
	)
	if err != nil {
		return err
	}
	req.ContentLength = 3
	done := make(chan error, 1)
	go func() {
		resp, requestErr := client.Do(req)
		if requestErr != nil {
			done <- requestErr
			return
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			done <- readErr
			return
		}
		if resp.StatusCode != http.StatusOK {
			done <- fmt.Errorf("slow progressive upload returned %s: %s", resp.Status, body)
			return
		}
		var got struct {
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			done <- err
			return
		}
		want := sha256.Sum256([]byte{0, 1, 2})
		if got.Bytes != 3 || got.SHA256 != fmt.Sprintf("%x", want) {
			done <- fmt.Errorf("slow progressive upload body mismatch: %+v", got)
			return
		}
		done <- nil
	}()
	for i := byte(0); i < 3; i++ {
		if _, err := writer.Write([]byte{i}); err != nil {
			writer.CloseWithError(err)
			return fmt.Errorf("write progressive chunk %d: %w", i, err)
		}
		if i != 2 {
			time.Sleep(gap)
		}
	}
	_ = writer.Close()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-time.After(8 * time.Second):
		cancel()
		return fmt.Errorf("progressive upload did not finish after its final byte")
	}
	if !reused {
		return fmt.Errorf("progressive upload did not reuse the existing HTTP/2 connection")
	}
	return nil
}

func checkResponseBodyStall(client *http.Client, host string, wait time.Duration) (streamResult, error) {
	var out streamResult
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/stall-download/response", nil)
	if err != nil {
		return out, err
	}
	firstConnCh := make(chan net.Conn, 1)
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		select {
		case firstConnCh <- info.Conn:
		default:
		}
	}}
	firstReq = firstReq.WithContext(httptrace.WithClientTrace(firstReq.Context(), trace))
	firstResp, err := client.Do(firstReq)
	if err != nil {
		return out, err
	}
	if firstResp.ProtoMajor != 2 || firstResp.StatusCode != http.StatusOK {
		_ = firstResp.Body.Close()
		return out, fmt.Errorf("large response returned %s over %s", firstResp.Status, firstResp.Proto)
	}
	defer firstResp.Body.Close()

	var firstConn net.Conn
	select {
	case firstConn = <-firstConnCh:
	case <-time.After(2 * time.Second):
		return out, fmt.Errorf("no connection recorded for stalled response")
	}

	stallStarted := time.Now()
	siblingDelay := 2 * time.Second
	if wait < siblingDelay {
		siblingDelay = wait / 2
	}
	if siblingDelay > 0 {
		time.Sleep(siblingDelay)
	}

	// Exercise multiplexing while the first response is still flow-control stalled.
	secondConn, reused, proto, status, body, siblingErr := get(client, host, "/test")
	if siblingErr != nil {
		out.siblingError = siblingErr.Error()
	} else {
		out.siblingReused = reused
		out.siblingSameConn = secondConn == firstConn
		if proto != "HTTP/2.0" || status != http.StatusOK || body != "http2-fixture /test" {
			out.siblingError = fmt.Sprintf("unexpected sibling response: proto=%s status=%d body=%q", proto, status, body)
		}
	}

	if remaining := wait - time.Since(stallStarted); remaining > 0 {
		time.Sleep(remaining)
	}

	readDone := make(chan error, 1)
	go func() {
		_, readErr := io.Copy(io.Discard, firstResp.Body)
		readDone <- readErr
	}()
	select {
	case readErr := <-readDone:
		elapsed := time.Since(stallStarted)
		if readErr == nil {
			out.responseReadError = "EOF"
		} else {
			out.responseReadError = readErr.Error()
		}
		if elapsed < wait-10*time.Second || readErr == nil {
			_ = firstResp.Body.Close()
			return out, fmt.Errorf("response body ended without a write timeout after %s: %v", elapsed, readErr)
		}
		out.timeoutDetected = true
		out.resetReleased = true
	case <-time.After(5 * time.Second):
		out.stallSurvived = true
		out.responseReadError = "body read remained pending beyond the post-deadline grace period"
		cancel()
	}

	// Close the completed/reset response body before asking net/http to reuse
	// the multiplexed connection for a new request.
	_ = firstResp.Body.Close()

	thirdConn, reused, proto, status, body, afterResetErr := get(client, host, "/test")
	if afterResetErr != nil {
		out.afterResetError = afterResetErr.Error()
		return out, fmt.Errorf("request after response reset failed: %w", afterResetErr)
	}
	out.afterResetReused = reused
	out.afterResetSameConn = thirdConn == firstConn
	if proto != "HTTP/2.0" || status != http.StatusOK || body != "http2-fixture /test" {
		out.afterResetError = fmt.Sprintf("unexpected post-reset response: proto=%s status=%d body=%q", proto, status, body)
	}
	return out, nil
}

func get(client *http.Client, host, path string) (net.Conn, bool, string, int, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var conn net.Conn
	var reused bool
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		conn = info.Conn
		reused = info.Reused
	}}
	req, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(ctx, trace),
		http.MethodGet,
		"https://"+host+path,
		nil,
	)
	if err != nil {
		return nil, false, "", 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return conn, reused, "", 0, "", err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return conn, reused, resp.Proto, resp.StatusCode, "", err
	}
	return conn, reused, resp.Proto, resp.StatusCode, string(body), nil
}

func write(out result) {
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
