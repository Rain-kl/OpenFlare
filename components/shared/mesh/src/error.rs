use thiserror::Error;

/// Errors returned by `openflare-mesh` routing and transport operations.
#[derive(Debug, Error)]
pub enum MeshError {
    #[error("no eligible mesh peer matched route filter")]
    NoEligiblePeer,
    #[error("mesh peer {0} is not connected")]
    PeerDisconnected(String),
    #[error("mesh request timed out")]
    Timeout,
    #[error("remote RPC failed: {0}")]
    Remote(String),
    #[error("mesh operation is unsupported: {0}")]
    Unsupported(String),
    #[error("mesh route error: {0}")]
    InvalidRoute(String),
    #[error("mesh capacity exhausted: {0}")]
    CapacityExhausted(String),
    #[error(transparent)]
    Internal(#[from] anyhow::Error),
}
