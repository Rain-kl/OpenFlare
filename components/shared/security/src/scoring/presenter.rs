//! Versioned 0..100 display risk index presenter decoupled from integer decision logic (§7).

use crate::error::SecurityError;
use serde::{Deserialize, Serialize};

/// Presentation mapping from raw integer evidence units `U` to a 0..100 display risk index (§7.1–§7.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum DisplayScale {
    /// Calibrated threshold anchor: `U >= b` maps strictly to `R(U) >= anchor_score` (default `70.0`).
    ThresholdAnchor {
        anchor_score: f64,
        raw_block_boundary: u64,
        scale_id: String,
    },
    /// Fixed global `H > 0` scale across versions.
    FixedH { h: f64, scale_id: String },
    /// Disabled (e.g. monitor-only or uncalibrated policies without finite boundaries).
    Disabled,
}

impl DisplayScale {
    pub fn scale_id(&self) -> &str {
        match self {
            Self::ThresholdAnchor { scale_id, .. } | Self::FixedH { scale_id, .. } => scale_id,
            Self::Disabled => "uncalibrated",
        }
    }

    /// Validates parameters and resolves `H > 0`, returning `None` when [`Self::Disabled`].
    pub fn resolve_h(&self) -> Result<Option<f64>, SecurityError> {
        match self {
            Self::Disabled => Ok(None),
            Self::FixedH { h, .. } => {
                if !h.is_finite() || *h <= 0.0 {
                    return Err(SecurityError::InvalidConfig(
                        "display scale H must be finite and > 0".into(),
                    ));
                }
                Ok(Some(*h))
            }
            Self::ThresholdAnchor {
                anchor_score,
                raw_block_boundary,
                ..
            } => {
                if !anchor_score.is_finite() || *anchor_score <= 0.0 || *anchor_score >= 100.0 {
                    return Err(SecurityError::InvalidConfig(
                        "display anchor_score must be in (0, 100)".into(),
                    ));
                }
                if *raw_block_boundary == 0 {
                    return Err(SecurityError::ZeroBlockBoundary);
                }
                let h = (*raw_block_boundary as f64) * (100.0 - *anchor_score) / *anchor_score;
                Ok(Some(h))
            }
        }
    }
}

/// Computes `R(U) = 100 * U / (U + H)` only when `score_complete` holds (§7.2, §11.5).
pub struct ScorePresenter;

impl ScorePresenter {
    pub fn present(scale: &DisplayScale, raw_units: u64, score_complete: bool) -> Option<f64> {
        if !score_complete {
            return None;
        }
        let h = scale.resolve_h().ok().flatten()?;
        if raw_units == 0 {
            return Some(0.0);
        }
        let u = raw_units as f64;
        Some((100.0 * u) / (u + h))
    }
}
