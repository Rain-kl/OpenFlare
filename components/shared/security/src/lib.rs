//! OpenFlare request-security analysis, feature identification, pluggable detection engines, and SCEF v2.1 scoring.

pub mod attack;
pub mod audit;
pub mod engine;
pub mod error;
pub mod features;
pub mod normalize;
pub mod request;
pub mod scoring;

pub use error::SecurityError;
pub use request::{InspectionCapability, InspectionPhase, SecurityRequest};
