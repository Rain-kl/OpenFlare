// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

//! Shared OpenFlare control-plane API envelope and generated domain clients.

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

/// Standard control-plane JSON response envelope `{ "error_msg": "", "data": ... }`.
#[derive(Debug, Clone, Deserialize, Serialize)]
pub struct ApiEnvelope<T> {
    #[serde(default)]
    pub error_msg: String,
    pub data: Option<T>,
}

impl<T> ApiEnvelope<T> {
    /// Unwraps `data`, returning an error when `error_msg` is non-empty or `data` is missing.
    pub fn into_result(self) -> Result<T> {
        if !self.error_msg.is_empty() {
            bail!("control plane error: {}", self.error_msg);
        }
        match self.data {
            Some(data) => Ok(data),
            None => bail!("control plane returned empty data payload"),
        }
    }
}

#[cfg(feature = "dns-agent")]
#[path = "generated/dns_agent.rs"]
pub mod dns_agent;
