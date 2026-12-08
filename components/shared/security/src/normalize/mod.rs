//! HTTP request semantic normalization and preprocessing.

pub mod body;
pub mod csrf;

pub use body::{
    prepare_body, skips_body_for_content_type, BodyPreparation, MAX_DECOMPRESSED_BODY_BYTES,
};
pub use csrf::csrf_context;

use crate::request::{InspectionPhase, SecurityRequest};

/// Normalized request view shared across detection strategies and SCEF evaluation.
#[derive(Debug)]
pub struct NormalizedRequest<'a> {
    pub raw: &'a SecurityRequest<'a>,
    pub full_uri: String,
    pub csrf_signal: Option<&'static str>,
    pub body_prep: BodyPreparation<'a>,
}

impl<'a> NormalizedRequest<'a> {
    /// Builds a normalized request view for the requested inspection phase.
    pub fn prepare(
        request: &'a SecurityRequest<'a>,
        phase: InspectionPhase,
        max_body_bytes: usize,
        compute_csrf: bool,
    ) -> Self {
        let (body_input, proxy_truncated) = match phase {
            InspectionPhase::HeadersOnly => (None, false),
            InspectionPhase::FullRequest => (request.body, request.body_truncated_by_proxy),
        };
        let body_prep = prepare_body(request.headers, body_input, max_body_bytes, proxy_truncated);
        let csrf_signal = if compute_csrf {
            csrf_context(request)
        } else {
            None
        };
        Self {
            raw: request,
            full_uri: request.full_uri(),
            csrf_signal,
            body_prep,
        }
    }
}
