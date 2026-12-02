use openflare_rathole_client::{materially_faster, probe_noise, PrimarySelection};
use openflare_tunnel_common::protocol::{TunnelDesiredAttachment, TunnelRelayCandidate, EDGE_TARGET_BASE};
use std::collections::{HashMap, HashSet};
use std::time::{Duration, Instant};
use tokio::net::TcpStream;

const PROBE_TIMEOUT: Duration = Duration::from_millis(2500);

#[derive(Debug, Clone)]
pub struct ProbedRelay {
    pub relay: TunnelRelayCandidate,
    pub healthy: bool,
    pub rtt_ms: Option<i64>,
    pub picked_transport: Option<String>,
}

pub async fn probe_candidates(
    client: &reqwest::Client,
    candidates: &[TunnelRelayCandidate],
    preferred_transport: &str,
    fallback_transports: &[String],
    client_proxy_url: Option<&str>,
) -> Vec<ProbedRelay> {
    let mut set = tokio::task::JoinSet::new();
    let ordered_prefs = resolve_transport_order(preferred_transport, fallback_transports);
    for candidate in candidates.iter().cloned() {
        let client = client.clone();
        let prefs = ordered_prefs.clone();
        let proxy = client_proxy_url.map(str::to_owned);
        set.spawn(async move {
            if candidate.draining {
                return ProbedRelay {
                    relay: candidate,
                    healthy: false,
                    rtt_ms: None,
                    picked_transport: None,
                };
            }
            if candidate.gateway_port == 0 {
                let rtt_ms = if prefs.iter().any(|transport| transport == "noise")
                    && candidate
                        .supported_transports
                        .iter()
                        .any(|transport| transport.eq_ignore_ascii_case("noise"))
                {
                    probe_noise(
                        &candidate.public_addr,
                        candidate.transport_port,
                        &candidate.noise_public_key,
                        proxy.as_deref(),
                        PROBE_TIMEOUT,
                    )
                    .await
                } else {
                    None
                };
                return ProbedRelay {
                    relay: candidate,
                    healthy: rtt_ms.is_some(),
                    rtt_ms,
                    picked_transport: rtt_ms.map(|_| "noise".to_owned()),
                };
            }
            let rtt_ms = probe_gateway_health(&client, &candidate).await;
            let picked_transport = if rtt_ms.is_some() {
                pick_reachable_transport(&candidate, &prefs, proxy.is_some()).await
            } else {
                None
            };
            let healthy = rtt_ms.is_some() && picked_transport.is_some();
            ProbedRelay {
                relay: candidate,
                healthy,
                rtt_ms,
                picked_transport,
            }
        });
    }

    let mut out = Vec::with_capacity(candidates.len());
    while let Some(res) = set.join_next().await {
        if let Ok(item) = res {
            out.push(item);
        }
    }
    out
}

pub fn resolve_transport_order(preferred: &str, fallbacks: &[String]) -> Vec<String> {
    let mut order = Vec::new();
    let pref = preferred.trim().to_ascii_lowercase();
    if !pref.is_empty() && pref != "auto" {
        order.push(pref);
    }
    let defaults = ["noise", "websocket", "tcp"];
    let fb_source: Vec<String> = if fallbacks.is_empty() {
        defaults.iter().map(|s| (*s).to_owned()).collect()
    } else {
        fallbacks.iter().map(|s| s.trim().to_ascii_lowercase()).collect()
    };
    for item in fb_source {
        if !item.is_empty() && !order.contains(&item) {
            order.push(item);
        }
    }
    if order.is_empty() {
        order.push("noise".to_owned());
    }
    order
}

async fn probe_gateway_health(client: &reqwest::Client, relay: &TunnelRelayCandidate) -> Option<i64> {
    if relay.gateway_port == 0 {
        return None;
    }
    let host = if !relay.gateway_addr.trim().is_empty() {
        relay.gateway_addr.trim()
    } else {
        relay.public_addr.trim()
    };
    if host.is_empty() {
        return None;
    }
    let scheme = if relay.gateway_tls { "https" } else { "http" };
    let path = if relay.health_path.starts_with('/') {
        relay.health_path.as_str()
    } else {
        "/_openflare/health"
    };
    let formatted_host = if host.contains(':') && !host.starts_with('[') {
        format!("[{host}]")
    } else {
        host.to_owned()
    };
    let url = format!("{scheme}://{formatted_host}:{}{path}", relay.gateway_port);
    let started = Instant::now();
    let resp = tokio::time::timeout(PROBE_TIMEOUT, client.get(url).send())
        .await
        .ok()?
        .ok()?;
    if !resp.status().is_success() {
        return None;
    }
    Some(started.elapsed().as_millis().max(1) as i64)
}

async fn pick_reachable_transport(
    relay: &TunnelRelayCandidate,
    prefs: &[String],
    has_proxy: bool,
) -> Option<String> {
    for transport in prefs {
        if !relay.supported_transports.is_empty()
            && !relay
                .supported_transports
                .iter()
                .any(|t| t.eq_ignore_ascii_case(transport))
        {
            continue;
        }
        let port = match transport.as_str() {
            "websocket" => relay.ws_port,
            "noise" | "tcp" => relay.transport_port,
            _ => continue,
        };
        if port == 0 {
            continue;
        }
        if has_proxy {
            return Some(transport.clone());
        }
        let host = relay.public_addr.trim();
        if host.is_empty() {
            continue;
        }
        if let Ok(Ok(_)) =
            tokio::time::timeout(PROBE_TIMEOUT, TcpStream::connect((host, port))).await
        {
            return Some(transport.clone());
        }
    }
    None
}

/// Ranks healthy, non-draining probed relays by RTT -> weight -> id, selecting up to `k`
/// relays while maximizing failure-domain (`zone_tag`) diversity first.
pub fn select_closest_k(probed: &[ProbedRelay], k: usize) -> Vec<TunnelDesiredAttachment> {
    select_closest_k_with_required(probed, k, &HashSet::new())
}

pub fn select_closest_k_with_required(
    probed: &[ProbedRelay],
    k: usize,
    required_ids: &HashSet<u64>,
) -> Vec<TunnelDesiredAttachment> {
    if k == 0 && required_ids.is_empty() {
        return Vec::new();
    }
    let mut eligible: Vec<&ProbedRelay> = probed
        .iter()
        .filter(|p| p.healthy && !p.relay.draining && p.picked_transport.is_some())
        .collect();
    eligible.sort_by(|a, b| {
        a.rtt_ms
            .unwrap_or(i64::MAX)
            .cmp(&b.rtt_ms.unwrap_or(i64::MAX))
            .then_with(|| b.relay.weight.cmp(&a.relay.weight))
            .then_with(|| a.relay.id.cmp(&b.relay.id))
    });

    let mut chosen: Vec<&ProbedRelay> = Vec::with_capacity(k);
    let mut used_ids = HashSet::new();
    let mut used_zones = HashSet::new();

    for item in &eligible {
        if required_ids.contains(&item.relay.id) && used_ids.insert(item.relay.id) {
            let zone = item.relay.zone_tag.trim();
            if !zone.is_empty() {
                used_zones.insert(zone.to_owned());
            }
            chosen.push(*item);
        }
    }
    let limit = k.max(chosen.len());

    for item in &eligible {
        if chosen.len() >= limit {
            break;
        }
        let zone = item.relay.zone_tag.trim();
        if !zone.is_empty() && !used_ids.contains(&item.relay.id) && used_zones.insert(zone.to_owned()) {
            used_ids.insert(item.relay.id);
            chosen.push(*item);
        }
    }
    for item in &eligible {
        if chosen.len() >= limit {
            break;
        }
        if used_ids.insert(item.relay.id) {
            chosen.push(*item);
        }
    }

    chosen
        .into_iter()
        .map(|item| TunnelDesiredAttachment {
            relay_id: item.relay.id,
            transport: item.picked_transport.clone().unwrap_or_else(|| "noise".into()),
            rtt_ms: item.rtt_ms.unwrap_or(1),
        })
        .collect()
}

/// Applies Make-Before-Break anti-flapping hysteresis when switching attached relays:
/// retains healthy active relays unless a candidate beats the slowest active relay by
/// >= 25% AND >= 15ms across 2 consecutive probe rounds.
#[derive(Debug, Default)]
pub struct RebalanceTracker {
    consecutive_wins: HashMap<u64, u8>,
    edge_probe_cursor: usize,
    primary: PrimarySelection,
}

impl RebalanceTracker {
    pub(crate) fn edge_probe_batch(
        &mut self,
        candidates: &[TunnelRelayCandidate],
        attached: &HashMap<u64, String>,
        stable: usize,
        required_ids: &HashSet<u64>,
    ) -> Vec<TunnelRelayCandidate> {
        let (mut established, other): (Vec<_>, Vec<_>) = candidates.iter()
            .filter(|candidate| candidate.id >= EDGE_TARGET_BASE && !candidate.draining)
            .cloned()
            .partition(|candidate| {
                attached.contains_key(&candidate.id) || required_ids.contains(&candidate.id)
            });
        if other.is_empty() {
            return established;
        }
        // One rotating probe slot. Empty stable slots can be filled in the same round.
        let extra = stable.saturating_sub(established.len()) + 1;
        if extra == 1 {
            if let Some(challenger) = other.iter().find(|candidate| self.consecutive_wins.contains_key(&candidate.id)) {
                established.push(challenger.clone());
                return established;
            }
        }
        let start = self.edge_probe_cursor % other.len();
        let count = extra.min(other.len());
        established.extend(other.iter().cycle().skip(start).take(count).cloned());
        self.edge_probe_cursor = (start + count) % other.len();
        established
    }

    pub fn order_primary(
        &mut self,
        desired: &mut [TunnelDesiredAttachment],
        is_verified: impl Fn(u64) -> bool,
        now: Instant,
    ) -> bool {
        let links = desired.iter().map(|item| (item.relay_id, item.rtt_ms, is_verified(item.relay_id)));
        let Some((id, changed)) = self.primary.select(links, now) else { return false };
        if let Some(index) = desired.iter().position(|item| item.relay_id == id) {
            desired.swap(0, index);
        }
        changed
    }

    pub fn decide(
        &mut self,
        probed: &[ProbedRelay],
        current_attached: &HashMap<u64, String>,
        closest_k: &[TunnelDesiredAttachment],
        k: usize,
    ) -> Vec<TunnelDesiredAttachment> {
        self.decide_with_required(probed, current_attached, closest_k, k, &HashSet::new())
    }

    pub fn decide_with_required(
        &mut self,
        probed: &[ProbedRelay],
        current_attached: &HashMap<u64, String>,
        closest_k: &[TunnelDesiredAttachment],
        k: usize,
        required_ids: &HashSet<u64>,
    ) -> Vec<TunnelDesiredAttachment> {
        if k == 0 && required_ids.is_empty() {
            return Vec::new();
        }
        if current_attached.is_empty() {
            self.consecutive_wins.clear();
            return closest_k.to_vec();
        }

        let probe_map: HashMap<u64, &ProbedRelay> =
            probed.iter().map(|p| (p.relay.id, p)).collect();

        // Keep currently attached relays that remain healthy, non-draining, and transport-compatible.
        let mut retained: Vec<TunnelDesiredAttachment> = current_attached
            .iter()
            .filter_map(|(&relay_id, _)| {
                let p = probe_map.get(&relay_id)?;
                if !p.healthy || p.relay.draining {
                    return None;
                }
                Some(TunnelDesiredAttachment {
                    relay_id,
                    transport: p.picked_transport.clone()?,
                    rtt_ms: p.rtt_ms.unwrap_or(1),
                })
            })
            .collect();

        // Always admit healthy required (L4-pinned) candidates first.
        for cand in closest_k {
            if required_ids.contains(&cand.relay_id)
                && !retained.iter().any(|r| r.relay_id == cand.relay_id)
            {
                retained.push(cand.clone());
            }
        }
        let required_count = retained
            .iter()
            .filter(|r| required_ids.contains(&r.relay_id))
            .count();
        let effective_k = k.max(required_count);

        // Fill vacant slots immediately if capacity grew or an attached relay became unhealthy.
        for cand in closest_k {
            if retained.len() >= effective_k {
                break;
            }
            if !retained.iter().any(|r| r.relay_id == cand.relay_id) {
                retained.push(cand.clone());
            }
        }

        if retained.len() < effective_k {
            return retained;
        }

        // Protect required (L4-pinned) relays from truncation or challenger eviction.
        retained.sort_by_key(|r| (!required_ids.contains(&r.relay_id), r.rtt_ms, r.relay_id));
        retained.truncate(effective_k);
        let Some(worst_idx) = retained
            .iter()
            .rposition(|r| !required_ids.contains(&r.relay_id))
        else {
            self.consecutive_wins.clear();
            return retained;
        };
        let worst = retained[worst_idx].clone();
        let challenger = closest_k
            .iter()
            .find(|c| !retained.iter().any(|r| r.relay_id == c.relay_id))
            .cloned();

        let Some(best_new) = challenger else {
            self.consecutive_wins.clear();
            return retained;
        };

        if materially_faster(best_new.rtt_ms, worst.rtt_ms) {
            let count = self.consecutive_wins.entry(best_new.relay_id).or_insert(0);
            *count = count.saturating_add(1);
            let current_wins = *count;
            self.consecutive_wins.retain(|id, _| *id == best_new.relay_id);
            if current_wins >= 2 {
                self.consecutive_wins.clear();
                retained.remove(worst_idx);
                retained.push(best_new);
                return retained;
            }
        } else {
            self.consecutive_wins.clear();
        }

        retained
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn primary_waits_for_review_and_uses_a_verified_backup_when_lost() {
        let mut selection = RebalanceTracker::default();
        let mut links = [
            TunnelDesiredAttachment { relay_id: 1, transport: "noise".into(), rtt_ms: 50 },
            TunnelDesiredAttachment { relay_id: 2, transport: "noise".into(), rtt_ms: 80 },
        ];
        let start = Instant::now();
        assert!(selection.order_primary(&mut links, |_| true, start));
        links[1].rtt_ms = 20;
        assert!(!selection.order_primary(&mut links, |_| true, start + Duration::from_secs(59)));
        assert_eq!(links[0].relay_id, 1);
        assert!(selection.order_primary(&mut links, |_| true, start + Duration::from_secs(60)));
        assert_eq!(links[0].relay_id, 2);
        assert!(selection.order_primary(&mut links, |id| id == 1, start + Duration::from_secs(61)));
        assert_eq!(links[0].relay_id, 1);
    }

    fn mk_probe(id: u64, zone: &str, rtt: i64, draining: bool) -> ProbedRelay {
        ProbedRelay {
            relay: TunnelRelayCandidate {
                id,
                relay_id: format!("relay-{id}"),
                pool_id: 1,
                name: format!("r{id}"),
                public_addr: "127.0.0.1".into(),
                transport_port: 7443,
                ws_port: 7444,
                gateway_addr: "127.0.0.1".into(),
                gateway_port: 8443,
                gateway_tls: false,
                health_path: "/_openflare/health".into(),
                supported_transports: vec!["noise".into()],
                noise_public_key: "pub".into(),
                geo_name: String::new(),
                geo_latitude: None,
                geo_longitude: None,
                zone_tag: zone.into(),
                weight: 100,
                draining,
            },
            healthy: !draining,
            rtt_ms: (!draining).then_some(rtt),
            picked_transport: (!draining).then(|| "noise".into()),
        }
    }

    #[test]
    fn selects_closest_k_across_zone_failure_domains_excluding_draining() {
        let probed = vec![
            mk_probe(1, "az-a", 10, false),
            mk_probe(2, "az-a", 12, false),
            mk_probe(3, "az-b", 25, false),
            mk_probe(4, "az-c", 5, true), // draining must be excluded
        ];
        let picked = select_closest_k(&probed, 2);
        let ids: Vec<u64> = picked.iter().map(|p| p.relay_id).collect();
        assert_eq!(ids, vec![1, 3]);
    }

    #[test]
    fn rebalance_hysteresis_requires_two_consecutive_wins() {
        let mut tracker = RebalanceTracker::default();
        let current = HashMap::from([(1u64, "noise".to_owned()), (2u64, "noise".to_owned())]);
        let probed = vec![
            mk_probe(1, "az-a", 40, false),
            mk_probe(2, "az-b", 100, false),
            mk_probe(3, "az-c", 20, false), // beats relay 2 (100ms) by 80ms & 80%
        ];
        let closest = select_closest_k(&probed, 2);
        let round1 = tracker.decide(&probed, &current, &closest, 2);
        assert!(round1.iter().any(|r| r.relay_id == 2));

        let round2 = tracker.decide(&probed, &current, &closest, 2);
        assert!(!round2.iter().any(|r| r.relay_id == 2));
        assert!(round2.iter().any(|r| r.relay_id == 3));
    }

    #[test]
    fn required_l4_edge_is_always_probed_selected_and_never_evicted() {
        let mut tracker = RebalanceTracker::default();
        let e1 = EDGE_TARGET_BASE + 1;
        let e2 = EDGE_TARGET_BASE + 2;
        let e3 = EDGE_TARGET_BASE + 3;
        let e4 = EDGE_TARGET_BASE + 4;
        let candidates = vec![
            mk_probe(e1, "", 10, false).relay,
            mk_probe(e2, "", 15, false).relay,
            mk_probe(e3, "", 80, false).relay,
            mk_probe(e4, "", 20, false).relay,
        ];
        let required = HashSet::from([e3]);
        let attached = HashMap::from([(e1, "noise".to_owned()), (e2, "noise".to_owned())]);
        let batch = tracker.edge_probe_batch(&candidates, &attached, 2, &required);
        let batch_ids: Vec<u64> = batch.iter().map(|c| c.id).collect();
        // Established (e1, e2) + required (e3) + 1 rotating probe slot (e4).
        assert_eq!(batch_ids, vec![e1, e2, e3, e4]);

        let probed = vec![
            mk_probe(e1, "", 10, false),
            mk_probe(e2, "", 15, false),
            mk_probe(e3, "", 80, false),
            mk_probe(e4, "", 20, false),
        ];
        let closest = select_closest_k_with_required(&probed, 2, &required);
        assert!(closest.iter().any(|d| d.relay_id == e3));
        assert_eq!(closest.len(), 2);

        // Even with e2 and e4 much faster than e3, e3 must never be evicted across rounds.
        let mut decided = tracker.decide_with_required(&probed, &attached, &closest, 2, &required);
        assert!(decided.iter().any(|d| d.relay_id == e3));
        decided = tracker.decide_with_required(&probed, &attached, &closest, 2, &required);
        assert!(decided.iter().any(|d| d.relay_id == e3));
    }

    #[test]
    fn three_edge_n2_m1_rotates_probe_stabilizes_primary_60s_and_fails_over_immediately() {
        let mut tracker = RebalanceTracker::default();
        let e1 = EDGE_TARGET_BASE + 1;
        let e2 = EDGE_TARGET_BASE + 2;
        let e3 = EDGE_TARGET_BASE + 3;
        let e4 = EDGE_TARGET_BASE + 4;
        let candidates = vec![
            mk_probe(e1, "", 25, false).relay,
            mk_probe(e2, "", 35, false).relay,
            mk_probe(e3, "", 90, false).relay,
            mk_probe(e4, "", 95, false).relay,
        ];
        let attached = HashMap::from([(e1, "noise".to_owned()), (e2, "noise".to_owned())]);
        let empty_req = HashSet::new();
        let b1 = tracker.edge_probe_batch(&candidates, &attached, 2, &empty_req);
        let b2 = tracker.edge_probe_batch(&candidates, &attached, 2, &empty_req);
        assert_eq!(b1.iter().map(|c| c.id).collect::<Vec<_>>(), vec![e1, e2, e3]);
        assert_eq!(b2.iter().map(|c| c.id).collect::<Vec<_>>(), vec![e1, e2, e4]);

        let t0 = Instant::now();
        let mut desired = vec![
            TunnelDesiredAttachment { relay_id: e1, transport: "noise".into(), rtt_ms: 40 },
            TunnelDesiredAttachment { relay_id: e2, transport: "noise".into(), rtt_ms: 45 },
        ];
        assert!(tracker.order_primary(&mut desired, |_| true, t0));
        assert_eq!(desired[0].relay_id, e1);

        // Minor fluctuation (e2=38ms vs e1=40ms) must not change primary even after 60s.
        desired[1].rtt_ms = 38;
        assert!(!tracker.order_primary(&mut desired, |_| true, t0 + Duration::from_secs(60)));
        assert_eq!(desired[0].relay_id, e1);

        // Material improvement (e2=10ms vs e1=40ms) waits for 60s review window.
        desired[1].rtt_ms = 10;
        assert!(!tracker.order_primary(&mut desired, |_| true, t0 + Duration::from_secs(119)));
        assert_eq!(desired[0].relay_id, e1);
        assert!(tracker.order_primary(&mut desired, |_| true, t0 + Duration::from_secs(120)));
        assert_eq!(desired[0].relay_id, e2);

        // Primary losing verified active state fails over immediately without waiting 60s.
        assert!(tracker.order_primary(&mut desired, |id| id == e1, t0 + Duration::from_secs(121)));
        assert_eq!(desired[0].relay_id, e1);
    }
}
