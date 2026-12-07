use super::{Kind, Object};
use openflare_mesh::RouteCandidate;
use sha2::{Digest, Sha256};

/// Selects at most two distinct `<20ms` peers for a read-only OFC lookup using HRW (Rendezvous
/// hashing) over candidate destinations for `Kind::Data` objects.
pub(super) fn select_targets(object: Object, candidates: &[RouteCandidate]) -> Vec<RouteCandidate> {
    if candidates.is_empty() {
        return Vec::new();
    }
    if object.kind != Kind::Data {
        return candidates.iter().take(2).cloned().collect();
    }

    let mut base = Sha256::new();
    base.update(b"openflare-ofc-fill-v1");
    base.update(object.project.to_be_bytes());
    base.update(object.deployment.to_be_bytes());
    base.update(object.artifact);
    let mut ranked: Vec<([u8; 32], usize)> = candidates
        .iter()
        .enumerate()
        .map(|(idx, route)| {
            let mut h = base.clone();
            h.update(route.destination.as_bytes());
            (h.finalize().into(), idx)
        })
        .collect();
    ranked.sort_unstable_by(|a, b| b.0.cmp(&a.0).then_with(|| a.1.cmp(&b.1)));

    let mut selected = Vec::with_capacity(2);
    for (_, idx) in ranked {
        let route = &candidates[idx];
        if !selected
            .iter()
            .any(|picked: &RouteCandidate| picked.destination == route.destination)
        {
            selected.push(route.clone());
            if selected.len() == 2 {
                break;
            }
        }
    }
    selected
}

#[cfg(test)]
mod tests {
    use super::*;
    use openflare_mesh::TransportKind;
    use std::time::Duration;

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
    fn hrw_selection_picks_two_distinct_consistent_targets() {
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
        let a = select_targets(object, &candidates);
        let b = select_targets(object, &candidates);
        assert_eq!(a.len(), 2);
        assert_eq!(a[0].destination, b[0].destination);
        assert_eq!(a[1].destination, b[1].destination);
        assert_ne!(a[0].destination, a[1].destination);
    }
}
