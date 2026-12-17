use super::{seconds, SitePerformance};
use anyhow::{ensure, Result};
use http::{HeaderName, HeaderValue, Method};
use pingora_http::{RequestHeader, ResponseHeader};
use serde::{Deserialize, Serialize};
use std::time::Duration;

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
enum Phase {
    Request,
    Response,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq)]
#[serde(deny_unknown_fields)]
pub(super) struct Rule {
    phase: Phase,
    #[serde(rename = "match")]
    conditions: Conditions,
    settings: SitePerformance,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, deny_unknown_fields)]
struct Conditions {
    path: Option<String>,
    path_prefix: Option<String>,
    method: Option<String>,
    header_name: Option<String>,
    header_value: Option<String>,
    content_type: Option<String>,
    status: Option<u16>,
}

impl Conditions {
    fn validate(&self, phase: Phase) -> Result<()> {
        ensure!(*self != Self::default(), "empty performance match");
        for value in [
            &self.path,
            &self.path_prefix,
            &self.method,
            &self.header_name,
            &self.header_value,
            &self.content_type,
        ]
        .into_iter()
        .flatten()
        {
            ensure!(
                !value.trim().is_empty()
                    && value.len() <= 1024
                    && HeaderValue::from_bytes(value.as_bytes()).is_ok(),
                "invalid performance condition"
            );
        }
        ensure!(
            self.path.is_none() || self.path_prefix.is_none(),
            "conflicting paths"
        );
        if let Some(path) = self.path.as_ref().or(self.path_prefix.as_ref()) {
            ensure!(
                path.starts_with('/') && !path.contains(['?', '#', ' ', '\t']),
                "invalid path"
            );
        }
        if let Some(method) = &self.method {
            ensure!(
                Method::from_bytes(method.as_bytes()).is_ok()
                    && !method.bytes().any(|b| b.is_ascii_lowercase()),
                "invalid method"
            );
        }
        ensure!(
            self.header_name.is_some() == self.header_value.is_some(),
            "incomplete header match"
        );
        if let Some(name) = &self.header_name {
            HeaderName::from_bytes(name.as_bytes())?;
        }
        ensure!(
            phase == Phase::Response || (self.status.is_none() && self.content_type.is_none()),
            "response condition in request phase"
        );
        ensure!(
            self.status.is_none_or(|v| (200..=599).contains(&v)),
            "invalid response status"
        );
        if let Some(mime) = &self.content_type {
            ensure!(
                mime.split_once('/').is_some_and(|(major, minor)| {
                    !major.contains('*')
                        && (!minor.contains('*') || minor == "*")
                        && HeaderName::from_bytes(major.as_bytes()).is_ok()
                        && HeaderName::from_bytes(minor.as_bytes()).is_ok()
                }),
                "invalid content type"
            );
        }
        Ok(())
    }

    fn request_matches(&self, req: &RequestHeader) -> bool {
        self.method
            .as_ref()
            .is_none_or(|v| req.method.as_str() == v)
            && self.path.as_ref().is_none_or(|v| req.uri.path() == v)
            && self
                .path_prefix
                .as_ref()
                .is_none_or(|v| req.uri.path().starts_with(v))
            && self
                .header_name
                .as_ref()
                .zip(self.header_value.as_ref())
                .is_none_or(|(name, expected)| {
                    req.headers
                        .get_all(name)
                        .iter()
                        .any(|v| v.as_bytes() == expected.as_bytes())
                })
    }

    fn response_matches(&self, resp: &ResponseHeader) -> bool {
        self.status.is_none_or(|v| resp.status.as_u16() == v)
            && self.content_type.as_ref().is_none_or(|expected| {
                let Some(value) = resp
                    .headers
                    .get(http::header::CONTENT_TYPE)
                    .and_then(|v| v.to_str().ok())
                else {
                    return false;
                };
                let mime = value.split(';').next().unwrap_or_default().trim();
                match expected.strip_suffix("/*") {
                    Some(kind) => mime.split_once('/').is_some_and(|(major, minor)| {
                        !minor.is_empty() && major.eq_ignore_ascii_case(kind)
                    }),
                    None => mime.eq_ignore_ascii_case(expected),
                }
            })
    }
}

// Keep the legal fields and merge order together. A rule is sparse, including
// explicit false and zero. The first matching rule wins for each field.
macro_rules! overlay {
    ($base:expr, $other:expr, $($key:ident),+) => {{
        $(if let Some(value) = $other.$key { $base.$key = Some(value); })+
    }}
}

impl SitePerformance {
    fn apply(&mut self, rule: &Rule) {
        let s = &rule.settings;
        if rule.phase == Phase::Request {
            overlay!(
                self,
                s,
                max_retries,
                connection_timeout,
                total_connection_timeout,
                read_timeout,
                write_timeout,
                idle_timeout,
                verify_cert,
                verify_hostname,
                upstream_alpn,
                cache_distributed_enabled,
                cache_max_object_mib,
                cache_lock_wait_timeout,
                cache_max_lock_retries,
                response_header_timeout,
                cache_bypass,
                upstream_identity
            );
        }
        overlay!(
            self,
            s,
            gzip_enabled,
            gzip_level,
            gzip_min_length,
            response_body_timeout,
            downstream_write_timeout,
            flush_immediately,
            cache_no_store
        );
    }

    pub(super) fn validate_rules(&self) -> Result<()> {
        ensure!(self.rules.len() <= 32, "too many performance rules");
        for rule in self.rules.iter() {
            rule.conditions.validate(rule.phase)?;
            ensure!(rule.settings.rules.is_empty(), "nested performance rules");
            rule.settings.validate_values()?;
            let mut applied = Self::default();
            applied.apply(rule);
            ensure!(
                applied != Self::default() && applied == rule.settings,
                "invalid performance rule settings"
            );
        }
        Ok(())
    }

    pub fn request_settings(&self, req: &RequestHeader) -> Self {
        let mut result = self.clone();
        for rule in self.rules.iter().rev() {
            if rule.phase == Phase::Request && rule.conditions.request_matches(req) {
                result.apply(rule);
            }
        }
        result
    }

    pub fn response_settings(&self, req: &RequestHeader, resp: &ResponseHeader) -> Self {
        let mut result = self.clone();
        for rule in self.rules.iter().rev() {
            if rule.phase == Phase::Response
                && rule.conditions.request_matches(req)
                && rule.conditions.response_matches(resp)
            {
                result.apply(rule);
            }
        }
        result
    }

    // The native client uses one read timeout for both phases. Keep its upper
    // bound, and let the duplex session enforce the active phase's deadline.
    pub fn transfer_timeouts(
        &self,
        peer: &mut pingora::upstreams::peer::HttpPeer,
        req: &RequestHeader,
    ) -> Option<(Option<Duration>, Option<Duration>)> {
        let read = peer.options.read_timeout;
        let header = self.response_header_timeout.map_or(read, seconds);
        let body = self.response_body_timeout.map_or(read, seconds);
        let mut limit = header.zip(body).map(|(h, b)| h.max(b));
        let mut needed = header != body || self.flush_immediately == Some(true);
        for rule in self.rules.iter() {
            if rule.phase != Phase::Response || !rule.conditions.request_matches(req) {
                continue;
            }
            if let Some(override_body) = rule.settings.response_body_timeout {
                needed = true;
                limit = limit.zip(seconds(override_body)).map(|(a, b)| a.max(b));
            }
            needed |= rule.settings.flush_immediately == Some(true);
        }
        peer.options.read_timeout = limit;
        needed.then_some((header, body))
    }

    pub fn has_rules(&self) -> bool {
        !self.rules.is_empty()
    }
}

#[cfg(test)]
#[path = "tests.rs"]
mod tests;
