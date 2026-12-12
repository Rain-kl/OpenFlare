use crate::transport::TransportKind;
use std::{
    collections::HashMap,
    sync::{Mutex, MutexGuard},
    time::{Duration, Instant},
};

const SAMPLE_STALE: Duration = Duration::from_secs(30);
const HOLD_DOWN: Duration = Duration::from_secs(10);
const BASE_BACKOFF: Duration = Duration::from_millis(500);
const MAX_BACKOFF: Duration = Duration::from_secs(10);
const QUANTUM_MICROS: u64 = 5_000;

#[derive(Clone, Copy)]
struct LinkQuality {
    ewma_rtt: Option<Duration>,
    last_seen: Instant,
    failure_streak: u32,
    retry_after: Option<Instant>,
    admitted: bool,
    quantized_micros: Option<u64>,
    quantized_at: Instant,
}

impl LinkQuality {
    fn new(now: Instant) -> Self {
        Self {
            ewma_rtt: None,
            last_seen: now,
            failure_streak: 0,
            retry_after: None,
            admitted: false,
            quantized_micros: None,
            quantized_at: now,
        }
    }
}

/// Tracks per-(peer, transport) EWMA network RTT, hysteresis thresholds, cooldowns, and quantized buckets.
#[derive(Default)]
pub struct QualityTracker {
    grpc: Mutex<HashMap<String, LinkQuality>>,
    quic: Mutex<HashMap<String, LinkQuality>>,
}

impl QualityTracker {
    fn links(&self, transport: TransportKind) -> MutexGuard<'_, HashMap<String, LinkQuality>> {
        match transport {
            TransportKind::Grpc => &self.grpc,
            TransportKind::Quic => &self.quic,
        }
        .lock()
        .expect("mesh quality lock poisoned")
    }

    /// Records a pure network RTT sample (e.g., from gRPC Ping or QUIC path RTT).
    pub fn record_rtt(&self, peer_id: &str, transport: TransportKind, sample: Duration) {
        let now = Instant::now();
        let sample = sample.max(Duration::from_micros(100));
        let mut links = self.links(transport);
        let entry = links
            .entry(peer_id.to_owned())
            .or_insert_with(|| LinkQuality::new(now));
        let reset_ewma = entry.ewma_rtt.is_none()
            || entry.failure_streak > 0
            || now.duration_since(entry.last_seen) > SAMPLE_STALE;
        let ewma = match entry.ewma_rtt {
            Some(prev) if !reset_ewma => prev.mul_f64(0.75) + sample.mul_f64(0.25),
            _ => sample,
        };
        entry.ewma_rtt = Some(ewma);
        entry.last_seen = now;
        entry.failure_streak = 0;
        entry.retry_after = None;

        let bucket = quantize_micros(ewma);
        match entry.quantized_micros {
            None => {
                entry.quantized_micros = Some(bucket);
                entry.quantized_at = now;
            }
            Some(prev_bucket) => {
                let diff = bucket.abs_diff(prev_bucket);
                if diff >= QUANTUM_MICROS * 2
                    || (diff >= QUANTUM_MICROS && now.duration_since(entry.quantized_at) >= HOLD_DOWN)
                {
                    entry.quantized_micros = Some(bucket);
                    entry.quantized_at = now;
                }
            }
        }
    }

    /// Records a transport/connection failure and applies bounded exponential cooldown.
    pub fn record_failure(&self, peer_id: &str, transport: TransportKind) {
        let now = Instant::now();
        let mut links = self.links(transport);
        let entry = links
            .entry(peer_id.to_owned())
            .or_insert_with(|| LinkQuality::new(now));
        entry.failure_streak = entry.failure_streak.saturating_add(1);
        let shift = entry.failure_streak.saturating_sub(1).min(5);
        let delay = BASE_BACKOFF.saturating_mul(1 << shift).min(MAX_BACKOFF);
        entry.retry_after = Some(now + delay);
        entry.admitted = false;
    }

    pub fn clear_peer(&self, peer_id: &str) {
        // Lock both in this order so a peer disappears from both transports atomically.
        let mut grpc = self.links(TransportKind::Grpc);
        let mut quic = self.links(TransportKind::Quic);
        grpc.remove(peer_id);
        quic.remove(peer_id);
    }

    /// Returns true if the peer is currently healthy (not in cooldown/stale) and passes
    /// hysteresis-smoothed `max_rtt` screening (admit <= 0.9 * max_rtt, evict > 1.1 * max_rtt).
    pub fn evaluate_link(
        &self,
        peer_id: &str,
        transport: TransportKind,
        max_rtt: Option<Duration>,
    ) -> Option<Duration> {
        let now = Instant::now();
        let mut links = self.links(transport);
        let entry = links.get_mut(peer_id)?;
        if entry.retry_after.is_some_and(|until| until > now) {
            return None;
        }
        if now.duration_since(entry.last_seen) > SAMPLE_STALE {
            entry.admitted = false;
            return None;
        }
        let ewma = entry.ewma_rtt?;
        if let Some(limit) = max_rtt {
            let admit_bound = limit.mul_f64(0.90);
            let evict_bound = limit.mul_f64(1.10);
            let within = if entry.admitted {
                ewma <= evict_bound
            } else {
                ewma <= admit_bound
            };
            entry.admitted = within;
            if !within {
                return None;
            }
        }
        Some(ewma)
    }

    /// Returns whether a peer is currently in failure cooldown (so probe loops can still re-check after backoff).
    pub fn in_cooldown(&self, peer_id: &str, transport: TransportKind) -> bool {
        let now = Instant::now();
        self.links(transport)
            .get(peer_id)
            .is_some_and(|entry| entry.retry_after.is_some_and(|until| until > now))
    }

    /// Computes how long the probe loop should sleep before the next probe pass, retrying promptly
    /// while peers are unprobed or waiting for a short failure cooldown to expire.
    pub fn next_probe_delay(
        &self,
        peer_ids: &[String],
        transport: TransportKind,
        steady_interval: Duration,
    ) -> Duration {
        if peer_ids.is_empty() {
            return steady_interval;
        }
        let now = Instant::now();
        let links = self.links(transport);
        let mut delay = steady_interval;
        for id in peer_ids {
            let Some(entry) = links.get(id) else {
                return Duration::from_millis(200).min(steady_interval);
            };
            if let Some(until) = entry.retry_after {
                let rem = until.saturating_duration_since(now);
                delay = delay.min(rem.max(Duration::from_millis(50)));
            } else if entry.ewma_rtt.is_none() {
                return Duration::from_millis(200).min(steady_interval);
            }
        }
        delay
    }

    /// Returns the 5ms-quantized RTT in microseconds for control-plane LSDB reporting.
    pub fn quantized_rtt_micros(&self, peer_id: &str, transport: TransportKind) -> Option<u64> {
        let now = Instant::now();
        let links = self.links(transport);
        let entry = links.get(peer_id)?;
        if now.duration_since(entry.last_seen) > SAMPLE_STALE {
            return None;
        }
        entry.quantized_micros
    }
}

/// Computes an operation deadline separating network delay (`2 * net_rtt`) from remote work (`op_budget`).
pub fn operation_timeout(
    estimated_rtt: Duration,
    op_budget: Duration,
    min_timeout: Duration,
    max_timeout: Duration,
) -> Duration {
    estimated_rtt
        .saturating_mul(2)
        .saturating_add(op_budget)
        .clamp(min_timeout, max_timeout)
}

fn quantize_micros(rtt: Duration) -> u64 {
    let ms = rtt.as_secs_f64() * 1000.0;
    let bucket_ms = ((ms.ceil() as u64).max(1)).div_ceil(5) * 5;
    bucket_ms.saturating_mul(1_000)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hysteresis_prevents_boundary_flapping() {
        let tracker = QualityTracker::default();
        let limit = Some(Duration::from_millis(20));

        // 19ms (> 18ms admit bound) starts un-admitted, so must not admit cleanly yet.
        tracker.record_rtt("n1", TransportKind::Grpc, Duration::from_millis(19));
        assert!(tracker
            .evaluate_link("n1", TransportKind::Grpc, limit)
            .is_none());

        // Drive EWMA below 18ms admit threshold.
        for _ in 0..8 {
            tracker.record_rtt("n1", TransportKind::Grpc, Duration::from_millis(10));
        }
        assert!(tracker
            .evaluate_link("n1", TransportKind::Grpc, limit)
            .is_some());

        // Push EWMA into the 19-21ms deadband: remains admitted until > 22ms!
        tracker.record_rtt("n1", TransportKind::Grpc, Duration::from_millis(21));
        assert!(tracker
            .evaluate_link("n1", TransportKind::Grpc, limit)
            .is_some());

        // Spike consistently past 22ms evict threshold -> evicted.
        for _ in 0..10 {
            tracker.record_rtt("n1", TransportKind::Grpc, Duration::from_millis(30));
        }
        assert!(tracker
            .evaluate_link("n1", TransportKind::Grpc, limit)
            .is_none());
    }

    #[test]
    fn transport_backoff_is_independent_and_clear_removes_only_that_peer() {
        use TransportKind::{Grpc, Quic};

        let tracker = QualityTracker::default();
        let rtt = Duration::from_millis(8);
        tracker.record_rtt("a", Quic, rtt);
        tracker.record_rtt("b", Grpc, rtt);
        tracker.record_failure("a", Grpc);
        let peers = ["a".to_owned()];
        let steady = Duration::from_secs(2);
        assert_eq!(tracker.next_probe_delay(&peers, Quic, steady), steady);
        assert!(tracker.next_probe_delay(&peers, Grpc, steady) <= BASE_BACKOFF);
        assert_eq!(tracker.evaluate_link("a", Quic, None), Some(rtt));
        assert_eq!(tracker.evaluate_link("a", Grpc, None), None);

        tracker.record_rtt("a", Grpc, rtt);
        tracker.clear_peer("a");
        for transport in [Grpc, Quic] {
            assert_eq!(tracker.evaluate_link("a", transport, None), None);
            assert_eq!(tracker.quantized_rtt_micros("a", transport), None);
        }
        assert_eq!(tracker.evaluate_link("b", Grpc, None), Some(rtt));
    }

    #[test]
    fn separates_network_rtt_from_operation_timeout() {
        let rtt = Duration::from_millis(18);
        let op = Duration::from_millis(45);
        assert_eq!(
            operation_timeout(
                rtt,
                op,
                Duration::from_millis(25),
                Duration::from_millis(200)
            ),
            Duration::from_millis(81)
        );
    }

    #[test]
    fn failure_recovery_does_not_poison_ewma_with_artificial_rtt() {
        let tracker = QualityTracker::default();
        tracker.record_failure("n1", TransportKind::Grpc);
        assert!(tracker
            .evaluate_link("n1", TransportKind::Grpc, Some(Duration::from_millis(20)))
            .is_none());
        assert!(tracker.quantized_rtt_micros("n1", TransportKind::Grpc).is_none());

        tracker.record_rtt("n1", TransportKind::Grpc, Duration::from_millis(1));
        let ewma = tracker
            .evaluate_link("n1", TransportKind::Grpc, Some(Duration::from_millis(20)))
            .expect("recovery sample under 20ms must admit immediately without 1s poison");
        assert_eq!(ewma, Duration::from_millis(1));
    }
}
