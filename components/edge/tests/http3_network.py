"""Bounded userspace UDP port forwarding for isolated HTTP/3 network tests.

This is a deterministic loopback NAT *emulator*, not a kernel NAT, public
network, external host, or proof of production firewall behavior. No privilege,
network namespace, external network interface, or persistent daemon is needed.
"""

import heapq
import random
import selectors
import socket
import threading
import time


class UdpPortForwarder:
    def __init__(self, target, *, listen=("127.0.0.1", 0), loss=0.0, latency_ms=0.0, jitter_ms=0.0, seed=1907):
        if not (0 <= loss <= 1 and latency_ms >= 0 and jitter_ms >= 0):
            raise ValueError("invalid UDP impairment")
        self.target = target
        self.loss = loss
        self.latency_ms = latency_ms
        self.jitter_ms = jitter_ms
        self.rng = random.Random(seed)
        family = socket.AF_INET6 if ":" in listen[0] else socket.AF_INET
        self.listener = socket.socket(family, socket.SOCK_DGRAM)
        try:
            if family == socket.AF_INET6:
                # Bind ::1 without shadowing the Edge's IPv4 listener on
                # the same UDP port. The relay still forwards to IPv4 Edge.
                self.listener.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 1)
            self.listener.bind(listen)
        except OSError:
            self.listener.close()
            raise
        self.listener.setblocking(False)
        self.listen = self.listener.getsockname()
        self.selector = selectors.DefaultSelector()
        self.selector.register(self.listener, selectors.EVENT_READ, None)
        self.sessions = {}
        self.last_seen = {}
        self.pending = []
        self.order = 0
        self.stop = threading.Event()
        self.thread = threading.Thread(target=self._serve, name="http3-test-udp-gateway", daemon=True)
        self.error = None
        self.stats = {"forwarded": 0, "dropped": 0, "upstream": 0,
                      "downstream": 0, "sessions": 0, "peak_sessions": 0, "bytes": 0}

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.stop.set()
        self.thread.join(timeout=3)
        if self.thread.is_alive():
            raise RuntimeError("UDP test gateway failed to stop")
        if self.error is not None:
            raise RuntimeError("UDP test gateway crashed") from self.error

    def _expire_sessions(self, *, now):
        # UDP has no close signal. Reclaim stale per-client mappings under
        # sustained handshake churn without evicting active QUIC connections.
        for address, last in sorted(self.last_seen.items(), key=lambda item: item[1]):
            if len(self.sessions) < 220 or now - last < 1.0:
                break
            egress = self.sessions.pop(address)
            self.last_seen.pop(address)
            self.selector.unregister(egress)
            egress.close()

    def _schedule(self, out, payload, addr):
        if self.rng.random() < self.loss or len(self.pending) >= 10000:
            self.stats["dropped"] += 1
            return
        self.order += 1
        delay = self.latency_ms + self.rng.uniform(0, self.jitter_ms)
        heapq.heappush(self.pending, (time.monotonic() + delay / 1000, self.order, out, payload, addr))

    def _drain(self):
        now = time.monotonic()
        while self.pending and self.pending[0][0] <= now:
            _, _, out, payload, addr = heapq.heappop(self.pending)
            try:
                out.sendto(payload, addr)
                self.stats["forwarded"] += 1
                self.stats["bytes"] += len(payload)
            except OSError:
                self.stats["dropped"] += 1

    def _serve(self):
        try:
            while not self.stop.is_set():
                self._drain()
                timeout = 0.03
                if self.pending:
                    timeout = min(timeout, max(0, self.pending[0][0] - time.monotonic()))
                for key, _ in self.selector.select(timeout):
                    incoming = key.fileobj
                    try:
                        payload, address = incoming.recvfrom(65535)
                    except BlockingIOError:
                        continue
                    if key.data is None:
                        self.stats["upstream"] += 1
                        client = self.sessions.get(address)
                        if client is None:
                            if len(self.sessions) >= 256:
                                self._expire_sessions(now=time.monotonic())
                            if len(self.sessions) >= 256:
                                self.stats["dropped"] += 1
                                continue
                            # Different source IP/port on the Edge-facing leg:
                            # clients use 127.0.0.1, Edge sees 127.0.0.42.
                            client = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                            client.bind(("127.0.0.42", 0))
                            client.setblocking(False)
                            self.selector.register(client, selectors.EVENT_READ, address)
                            self.sessions[address] = client
                            self.stats["sessions"] += 1
                            self.stats["peak_sessions"] = max(
                                self.stats["peak_sessions"], len(self.sessions))
                        self.last_seen[address] = time.monotonic()
                        self._schedule(client, payload, self.target)
                    else:
                        self.stats["downstream"] += 1
                        self.last_seen[key.data] = time.monotonic()
                        self._schedule(self.listener, payload, key.data)
            self._drain()
        except Exception as error:
            self.error = error
        finally:
            for client in self.sessions.values():
                self.selector.unregister(client)
                client.close()
            self.selector.unregister(self.listener)
            self.listener.close()
            self.selector.close()


def _percentile(samples, fraction):
    ordered = sorted(samples)
    assert ordered, "no successful HTTP/3 samples"
    return round(ordered[min(len(ordered) - 1, int((len(ordered) - 1) * fraction))], 2)


def _edge_usage(pid):
    """Best-effort Linux measurements, independent from the QUIC client."""
    with open(f"/proc/{pid}/stat", encoding="ascii") as stream:
        fields = stream.read().split(") ", 1)[1].split()
    cpu_seconds = (int(fields[11]) + int(fields[12])) / __import__("os").sysconf("SC_CLK_TCK")
    with open(f"/proc/{pid}/status", encoding="ascii") as stream:
        rss_kib = next(int(line.split()[1]) for line in stream if line.startswith("VmRSS:"))
    return cpu_seconds, rss_kib


def measure(label, probe, *, edge_pid, workers, batches, repeat):
    from concurrent.futures import ThreadPoolExecutor, as_completed
    cpu_start, rss_before = _edge_usage(edge_pid)
    started = time.monotonic()
    peak = [rss_before]
    stop_sample = threading.Event()

    def sampler():
        while not stop_sample.wait(0.08):
            try:
                peak.append(_edge_usage(edge_pid)[1])
            except OSError:
                pass

    sampler_thread = threading.Thread(target=sampler, daemon=True)
    sampler_thread.start()
    try:
        with ThreadPoolExecutor(max_workers=workers) as pool:
            futures = [pool.submit(probe, idx, repeat) for idx in range(batches)]
            responses = [future.result() for future in as_completed(futures)]
    finally:
        stop_sample.set()
        sampler_thread.join(timeout=2)
    duration = time.monotonic() - started
    cpu_end, rss_after = _edge_usage(edge_pid)
    latencies = []
    handshakes = []
    for response in responses:
        assert response["status"] == 200 and response["repeat"] == repeat, (label, response)
        latencies.extend(response["request_ms"])
        handshakes.append(response["handshake_ms"])
    assert len(latencies) == batches * repeat
    result = {
        "name": label,
        "requests": len(latencies),
        "connections": len(handshakes),
        "seconds": round(duration, 3),
        "requests_per_second": round(len(latencies) / duration, 1),
        "request_p50_ms": _percentile(latencies, 0.50),
        "request_p95_ms": _percentile(latencies, 0.95),
        "request_p99_ms": _percentile(latencies, 0.99),
        "handshake_p95_ms": _percentile(handshakes, 0.95),
        "edge_cpu_cores": round((cpu_end - cpu_start) / duration, 2),
        "edge_rss_start_mib": round(rss_before / 1024, 1),
        "edge_rss_peak_mib": round(max(peak + [rss_after]) / 1024, 1),
    }
    return result


def run_network_trials(probe, edge_pid, udp_port, root, tcp_fallback):
    """Opt-in, finite synthetic network tests; no recurring monitoring."""
    import json
    target = ("127.0.0.1", udp_port)
    records = []
    # The direct baseline controls for the same binary and client/process cost.
    baseline = measure(
        "direct-local-udp", lambda index, repeats: probe(path=f"/net-{index}", repeat=repeats),
        edge_pid=edge_pid, workers=8, batches=32, repeat=8,
    )
    records.append(baseline)
    print("NETWORK", json.dumps(baseline, sort_keys=True), flush=True)

    with UdpPortForwarder(target) as gateway:
        nat_response = probe("waf.edge.test", "/gateway-identity", listen=gateway.listen[1])
        assert nat_response["status"] == 200, ("gateway-address-not-preserved", nat_response)
        via_nat = measure(
            "translated-udp-port", lambda index, repeats: probe(
                path=f"/nat-{index}", repeat=repeats, listen=gateway.listen[1]),
            edge_pid=edge_pid, workers=8, batches=32, repeat=8,
        )
    via_nat["gateway"] = gateway.stats.copy()
    assert via_nat["gateway"]["sessions"] >= 2
    assert via_nat["gateway"]["forwarded"] >= via_nat["requests"]
    records.append(via_nat)
    print("NETWORK", json.dumps(via_nat, sort_keys=True), flush=True)

    with UdpPortForwarder(target, loss=0.025, latency_ms=10, jitter_ms=5) as gateway:
        impaired = measure(
            "udp-2.5pct-loss-10-15ms-oneway", lambda index, repeats: probe(
                path=f"/loss-{index}", repeat=repeats, listen=gateway.listen[1]),
            edge_pid=edge_pid, workers=8, batches=24, repeat=8,
        )
    impaired["gateway"] = gateway.stats.copy()
    assert impaired["gateway"]["dropped"] > 0, "loss injection did not occur"
    records.append(impaired)
    print("NETWORK", json.dumps(impaired, sort_keys=True), flush=True)

    # Block UDP completely and confirm the independent TCP path still works.
    with UdpPortForwarder(target, loss=1.0) as gateway:
        try:
            probe(path="/blocked-udp", listen=gateway.listen[1])
        except AssertionError as error:
            assert "timed out" in str(error) or "connection" in str(error).lower(), str(error)
        else:
            raise AssertionError("fully dropped UDP unexpectedly produced an HTTP/3 response")
        fallback = tcp_fallback("--http2")
        assert fallback[0] == "origin.test /fallback" and fallback[1:] == ["200", "2"], fallback
    blocked = {"name": "fully-blocked-udp", "expected_http3_failure": True,
               "tcp_h2_fallback": True, "gateway": gateway.stats.copy()}
    records.append(blocked)
    print("NETWORK", json.dumps(blocked, sort_keys=True), flush=True)

    path = root / "http3-network-results.json"
    path.write_text(json.dumps({"mode": "unprivileged-loopback-udp-forwarder",
                                "limitations": "not a public endpoint, kernel NAT or real internet impairment",
                                "results": records}, indent=2) + "\n")
    print("PASS UDP gateway port translation, NAT-source policy, deterministic loss/delay load, TCP fallback", flush=True)
    return records


def run_overlapping_process_trial(probe, origin, old_edge, args, env, root, udp_port,
                                  *, trial=0):
    """Two independent local Edge workers bind one UDP port via SO_REUSEPORT.

    This is *not* Pingora's in-place binary upgrade: separate state dirs let us
    exercise the same Linux UDP port sharing safely without touching the old
    process's control lock or deployed infrastructure.
    """
    from concurrent.futures import ThreadPoolExecutor
    import json
    import subprocess
    from runtime_smoke import unused_port, wait_for

    second_state = root / f"overlapping-edge-state-{trial}"
    second_state.mkdir()
    # New Edge should start with the same persisted startup policy as the old
    # worker. Otherwise it may self-restart during the overlap, conflating
    # SO_REUSEPORT routing with an unrelated performance-policy reload.
    import shutil
    shutil.copy2(root / "state" / "performance-policy.json",
                 second_state / "performance-policy.json")
    second_args = list(args)
    second_args[second_args.index("--state-dir") + 1] = str(second_state)
    second_args[second_args.index("--http-listen") + 1] = f"127.0.0.1:{unused_port()}"
    second_args[second_args.index("--tls-listen") + 1] = f"127.0.0.1:{unused_port()}"
    second_log = root / f"overlapping-edge-{trial}.log"
    origin.slow_h3_entered.clear()
    origin.slow_h3_release.clear()
    new_worker = None
    old_results = []
    try:
        with ThreadPoolExecutor(max_workers=8) as clients:
            old_requests = [clients.submit(
                probe, "edge.test", "/slow-h3", timeout_seconds=45) for _ in range(8)]
            wait_for(origin.slow_h3_entered.is_set, seconds=8)
            time.sleep(0.1)
            with second_log.open("w") as log:
                new_worker = subprocess.Popen(second_args, env=env, stdout=log, stderr=subprocess.STDOUT)
                try:
                    wait_for(lambda: (second_state / "ready.json").is_file()
                             and new_worker.poll() is None, seconds=35)
                    ready = json.loads((second_state / "ready.json").read_text())
                    assert ready["pid"] == new_worker.pid, ready
                    assert old_edge.poll() is None
                    # Vary client UDP ports while both listeners compete for
                    # QUIC packets. Shared sockets require stable routing of
                    # each connection's handshake and stream packets.
                    with ThreadPoolExecutor(max_workers=8) as fresh:
                        concurrent = list(fresh.map(
                            lambda index: probe(path=f"/overlap-{index}"), range(24)))
                    statuses = [row["status"] for row in concurrent]
                    assert all(status == 200 for status in statuses), {
                        "statuses": statuses,
                        "new_worker_pid": new_worker.pid,
                        "new_worker_exit": new_worker.poll(),
                    }
                finally:
                    origin.slow_h3_release.set()
                for request in old_requests:
                    try:
                        old_results.append(request.result(timeout=45))
                    except Exception as error:
                        old_results.append({"error": str(error)})
                assert old_edge.poll() is None
                for row in old_results:
                    assert row.get("status") == 200 and row.get("body") == "slow-origin-ok", [
                        {"status": r.get("status"), "error": r.get("error")}
                        for r in old_results
                    ]
                new_worker.terminate()
                new_worker.wait(timeout=12)
                after = probe(path="/old-worker-still-serves")
                assert after["status"] == 200, after
    except Exception:
        if second_log.is_file():
            print("OVERLAPPING EDGE LOG", second_log.read_text()[-6000:], flush=True)
        raise
    finally:
        origin.slow_h3_release.set()
        if new_worker is not None and new_worker.poll() is None:
            new_worker.terminate()
            try:
                new_worker.wait(timeout=9)
            except subprocess.TimeoutExpired:
                new_worker.kill()
                new_worker.wait(timeout=5)
    print(f"PASS SO_REUSEPORT overlap trial {trial}: 24 new and 8 pre-existing H3 requests survived", flush=True)
    return {"name": "overlapping-edge-so-reuseport", "trial": trial,
            "existing_quic_requests": 8,
            "new_quic_requests": 24, "existing_completed": len(old_results),
            "remaining_worker_healthy": True}


def run_sustained_trial(probe, controller, edge_pid, udp_port, *, seconds=30, workers=8):
    """Finite high-churn UDP/NAT soak; records Edge RSS and QUIC latencies.

    This is deliberately separate from the fast CI fixture and has an exact
    duration. Unlike an open-ended monitor it stops once the bounded run ends.
    """
    from concurrent.futures import ThreadPoolExecutor
    from runtime_smoke import wait_for
    import json

    if not (10 <= seconds <= 90 and 1 <= workers <= 16):
        raise ValueError("unsupported soak-test bounds")
    with UdpPortForwarder(("127.0.0.1", udp_port)) as gateway:
        cpu_start, rss_before = _edge_usage(edge_pid)
        peak = [rss_before]
        stop_sample = threading.Event()
        samples = []
        handshakes = []
        started = time.monotonic()
        deadline = started + seconds

        def sampler():
            while not stop_sample.wait(0.1):
                try:
                    peak.append(_edge_usage(edge_pid)[1])
                except OSError:
                    break

        def worker(index):
            count = 0
            while time.monotonic() < deadline:
                response = probe(path=f"/sustained-{index}", repeat=8, listen=gateway.listen[1])
                assert response["status"] == 200 and response["repeat"] == 8, response
                assert response["body"] == f"origin.test /sustained-{index}", response
                samples.extend(response["request_ms"])
                handshakes.append(response["handshake_ms"])
                count += 8
            return count

        def waf_during_load():
            time.sleep(seconds / 2)
            result = probe("strict.edge.test", "/waf-body-fixture", method="POST",
                           body='{"template":"{% sample %}"}',
                           headers=["content-type: application/json"])
            assert result["status"] == 403, result
            return result["status"]

        watcher = threading.Thread(target=sampler, name="http3-load-memory-sampler", daemon=True)
        watcher.start()
        try:
            with ThreadPoolExecutor(max_workers=workers + 1) as pool:
                jobs = [pool.submit(worker, index) for index in range(workers)]
                audit_result = pool.submit(waf_during_load)
                completed = sum(job.result() for job in jobs)
                assert audit_result.result(timeout=12) == 403
        finally:
            stop_sample.set()
            watcher.join(timeout=3)
        duration = time.monotonic() - started
        cpu_end, rss_after = _edge_usage(edge_pid)
        result = {
            "name": "soak-loopback-udp-translation",
            "duration_seconds": round(duration, 2),
            "clients": workers,
            "requests": completed,
            "connections": len(handshakes),
            "requests_per_second": round(completed / duration, 1),
            "request_p50_ms": _percentile(samples, 0.50),
            "request_p95_ms": _percentile(samples, 0.95),
            "request_p99_ms": _percentile(samples, 0.99),
            "handshake_p95_ms": _percentile(handshakes, 0.95),
            "edge_cpu_cores": round((cpu_end - cpu_start) / duration, 2),
            "edge_rss_start_mib": round(rss_before / 1024, 1),
            "edge_rss_peak_mib": round(max(peak + [rss_after]) / 1024, 1),
            "gateway": gateway.stats.copy(),
        }
        assert completed == len(samples) and completed >= 1000, result
        assert (max(peak + [rss_after]) - rss_before) / 1024 < 128, (
            "Edge memory growth exceeds 128 MiB in a bounded soak", result)
        assert gateway.stats["dropped"] == 0, (
            "NAT gateway exhausted mappings or packet queue without injected loss", result)
        # A WAF block *during* a saturated access-log queue must be delivered
        # over Controller's normal heartbeat path, not only after load ends.
        wait_for(lambda: any(
            row["host"] == "strict.edge.test" and row.get("waf", {}).get("action") == "blocked"
            for heartbeat in controller.heartbeats
            for row in heartbeat.get("access_logs", [])
        ), seconds=18)
        result["waf_audit_during_load_delivered"] = True
        print("SOAK", json.dumps(result, sort_keys=True), flush=True)
        print("PASS sustained HTTP/3 QUIC requests through UDP port translator", flush=True)
        return result
