//! OpenFlare request-security analysis, feature identification, pluggable detection engines, and SCEF v2.1 scoring.

pub mod admission;
pub mod attack;
pub mod audit;
pub mod behavior;
#[cfg(feature = "calibration")]
pub mod calibration;
pub mod engine;
pub mod error;
pub mod features;
pub mod normalize;
pub mod request;
pub mod scoring;
pub mod snapshot;

pub use admission::{
    AdmissionController, AdmissionMetricsSnapshot, AdmissionRejection, AdmissionScope,
    BoundedSecurityExecutor, BufferReservation, CancelToken, ExecutionHandle, ExecutionOutcome,
    ExecutionPermit, QueuePermit, ResourceLimits,
};
pub use engine::{InspectionFailureReason, InspectionStatus};
pub use error::SecurityError;
pub use request::{InspectionCapability, InspectionPhase, SecurityRequest};
pub use snapshot::{
    CompiledSignedSnapshot, PolicySnapshotPayload, ResourceLimitsSpec, RollbackAuthorization,
    SignatureAlgorithm, SignedPolicySnapshot, SnapshotProvenance, SnapshotRegistry,
    SnapshotVerifyKey, SnapshotVerifyKeyRing,
};
