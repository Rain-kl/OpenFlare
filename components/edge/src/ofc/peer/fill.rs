use super::{Kind, Object};
use openflare_mesh::RouteCandidate;
use sha2::{Digest, Sha256};
use std::time::Duration;

pub(super) const FILL_ATTEMPT_BUDGET: Duration = Duration::from_millis(60);
pub(crate) const FILL_SERVER_BUDGET: Duration = Duration::from_millis(80);

/// Selects at most two distinct `<20ms` peers for an OFC request using HRW (Rendezvous hashing)
/// over `[self_id] + candidate_destinations`.
///
/// Returns `(route, allow_origin_fill)` pairs. When `self_id` is the canonical HRW owner for a
/// `Kind::Data` object, remote peers are queried read-only (`allow_origin_fill = false`) so the
/// node avoids recursively triggering an origin fill on a non-owner neighbor.
pub(super) fn select_targets(
    self_id: &str,
    object: Object,
    candidates: &[RouteCandidate],
) -> Vec<(RouteCandidate, bool)> {
    if candidates.is_empty() {
        return Vec::new();
    }
    if object.kind != Kind::Data {
        return candidates
            .iter()
            .take(2)
            .cloned()
            .map(|route| (route, false))
            .collect();
    }

    let mut base = Sha256::new();
    base.update(b"openflare-ofc-fill-v1");
    base.update(object.project.to_be_bytes());
    base.update(object.deployment.to_be_bytes());
    base.update(object.artifact);
    let score = |node_id: &str| -> [u8; 32] {
        let mut h = base.clone();
        h.update(node_id.as_bytes());
        h.finalize().into()
    };

    let self_score = score(self_id);
    let mut ranked: Vec<([u8; 32], usize)> = candidates
        .iter()
        .enumerate()
        .map(|(idx, route)| (score(&route.destination), idx))
        .collect();
    ranked.sort_unstable_by(|a, b| b.0.cmp(&a.0).then_with(|| a.1.cmp(&b.1)));

    let top_idx = ranked[0].1;
    let self_is_owner = self_score >= ranked[0].0;
    let mut selected = Vec::with_capacity(2);
    selected.push((candidates[top_idx].clone(), !self_is_owner));

    // Add one distinct lowest-RTT backup peer for read-only cache fallback.
    for candidate in candidates {
        if candidate.destination != candidates[top_idx].destination {
            selected.push((candidate.clone(), false));
            break;
        }
    }
    selected
}

#[cfg(test)]
mod tests {
    use super::*;
    use openflare_mesh::TransportKind;

    fn candidate(id: &str, rtt_ms: u64) -> RouteCandidate {
        RouteCandidate {
            destination: id.to_owned(),
            first_hop: id.to_owned(),
            path: vec!["self".to_owned(), id.to_owned()],
            estimated_rtt: Duration::from_millis(rtt_ms),
            hops: 1,
            transport: TransportKind::Grpc,
        }
    }

    #[test]
    fn hrw_selection_picks_consistent_owner_and_distinct_backup() {
        let object = Object {
            project: 42,
            deployment: 7,
            artifact: [9u8; 32],
            kind: Kind::Data,
        };
        let candidates = vec![
            candidate("edge-1", 4),
            candidate("edge-2", 8),
            candidate("edge-3", 12),
        ];
        let a = select_targets("edge-self", object, &candidates);
        let b = select_targets("edge-self", object, &candidates);
        assert_eq!(a.len(), 2);
        assert_eq!(a[0].0.destination, b[0].0.destination);
        assert_ne!(a[0].0.destination, a[1].0.destination);
    }
}
