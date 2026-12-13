use super::{Kind, Object};
use openflare_mesh::RouteCandidate;
use sha2::{Digest, Sha256};

/// Index reads keep the input RTT order. Data reads use the artifact's HRW affinity.
pub(super) fn select_targets(
    object: Object,
    routes: Vec<RouteCandidate>,
) -> [Option<RouteCandidate>; 2] {
    if object.kind == Kind::Index {
        let mut routes = routes.into_iter();
        return [routes.next(), routes.next()];
    }
    let mut base = Sha256::new();
    base.update(b"openflare-ofc-fill-v1");
    base.update(object.project.to_be_bytes());
    base.update(object.deployment.to_be_bytes());
    base.update(object.artifact);
    hrw_pair(routes, base, None)
}

/// HTTP affinity is shared across Vary variants. The local owner needs only one backup.
pub fn select_http_peers(
    self_id: &str,
    primary: [u8; 16],
    routes: Vec<RouteCandidate>,
) -> [Option<RouteCandidate>; 2] {
    let mut base = Sha256::new();
    base.update(b"openflare-http-cache-v1");
    base.update(primary);
    hrw_pair(routes, base, Some(self_id))
}

// Strict comparisons preserve route order on ties. Move the winners out so a
// stalled peer read retains neither a full route list nor cloned paths.
fn hrw_pair(
    routes: Vec<RouteCandidate>,
    base: Sha256,
    local: Option<&str>,
) -> [Option<RouteCandidate>; 2] {
    let score =
        |id: &str| -> [u8; 32] { base.clone().chain_update(id.as_bytes()).finalize().into() };
    let mut routes = routes.into_iter();
    let Some(first) = routes.next() else {
        return [None, None];
    };
    if routes.as_slice().is_empty() {
        return [Some(first), None];
    }
    let mut best = (score(&first.destination), first);
    let mut backup = None;
    for route in routes {
        if route.destination == best.1.destination {
            continue;
        }
        let candidate = (score(&route.destination), route);
        if candidate.0 > best.0 {
            backup = Some(std::mem::replace(&mut best, candidate));
        } else if backup.as_ref().is_none_or(|(s, _)| candidate.0 > *s) {
            backup = Some(candidate);
        }
    }
    if local.is_some_and(|id| score(id) >= best.0) {
        backup = None;
    }
    [Some(best.1), backup.map(|(_, route)| route)]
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
        // Pin the original HRW order, including duplicate paths with different RTTs.
        let first = [Some(candidates[1].clone()), Some(candidates[0].clone())];
        assert_eq!(select_targets(object, candidates.clone()), first);
        let mut duplicate = candidates.clone();
        duplicate.push(candidate("edge-2", 18));
        assert_eq!(select_targets(object, duplicate), first);
        let by_rtt = [Some(candidates[0].clone()), Some(candidates[1].clone())];
        let mut other_project = object;
        other_project.project = 43;
        assert_eq!(select_targets(other_project, candidates.clone()), by_rtt);

        let mut index = object;
        index.kind = Kind::Index;
        assert_eq!(select_targets(index, candidates), by_rtt);
    }
}
