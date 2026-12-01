use super::{
    Candidate, Kind, Object, PathKey, Request, SourcePriority, State, Topology, DIRECTORY_LEASE,
};
use anyhow::{ensure, Result};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::time::{Duration, Instant};

const MAX_OWNERS: usize = 16;
const MAX_OWNER_RTT: Duration = Duration::from_millis(12);
pub(super) const FILL_ATTEMPT_BUDGET: Duration = Duration::from_millis(60);
pub(crate) const FILL_SERVER_BUDGET: Duration = Duration::from_millis(80);

pub(crate) struct Owners {
    members: Vec<String>,
    revision: String,
    expires: Instant,
}

impl Owners {
    pub(super) fn revision(&self) -> &str {
        &self.revision
    }

    pub(crate) fn new(members: Vec<String>, revision: String) -> Result<Self> {
        ensure!(
            (1..=MAX_OWNERS).contains(&members.len())
                && members.iter().all(|id| (1..=64).contains(&id.len()))
                && members.windows(2).all(|pair| pair[0] < pair[1]),
            "invalid OFC fill owner directory"
        );
        Ok(Self {
            members,
            revision,
            expires: Instant::now() + DIRECTORY_LEASE,
        })
    }

    pub(super) fn owner(&self, object: Object, now: Instant) -> Option<&str> {
        if now >= self.expires || object.kind != Kind::Data {
            return None;
        }
        let mut key = Sha256::new();
        key.update(b"openflare-ofc-fill-v1");
        key.update(object.project.to_be_bytes());
        key.update(object.deployment.to_be_bytes());
        key.update(object.artifact);
        self.members
            .iter()
            .max_by_key(|id| {
                let mut hash = key.clone();
                hash.update(id.as_bytes());
                hash.finalize()
            })
            .map(String::as_str)
    }

    pub(super) fn authorizes(&self, node: &str, fill: &FillRequest<Request>) -> bool {
        self.revision == fill.owners && self.owner(fill.fill.object, Instant::now()) == Some(node)
    }
}

#[derive(Serialize, Deserialize)]
pub(super) struct FillRequest<T> {
    pub(super) fill: T,
    pub(super) owners: String,
}

impl State {
    pub(super) fn fill_candidate(
        &self,
        topology: &Topology,
        node: &str,
        object: Object,
        now: Instant,
    ) -> Option<Candidate> {
        let owners = self.owners.as_ref()?;
        let owner = owners.owner(object, now)?;
        if owner == node {
            return None;
        }
        let peer = topology.connection(owner)?;
        if peer.backbone {
            return None;
        }
        let rtt = peer.connection.rtt();
        if rtt > MAX_OWNER_RTT {
            return None;
        }
        let key = PathKey {
            first: peer.connection.stable_id(),
            downstream: Vec::new(),
            fill: true,
        };
        if self
            .reads
            .peek(&key)
            .and_then(|quality| quality.retry_after)
            .is_some_and(|until| until > now)
        {
            return None;
        }
        Some(Candidate {
            node: owner.to_owned(),
            connection: peer.connection.clone(),
            key,
            route: None,
            owners: Some(owners.revision.clone()),
            source_priority: SourcePriority::Located,
            unknown: true,
            cost: rtt,
            first_response_budget: FILL_ATTEMPT_BUDGET,
            backbone: false,
        })
    }
}
