//! Protocol-agnostic HTTP request representation and inspection phase types.

use serde::{Deserialize, Serialize};

/// Protocol-agnostic single-request security input passed from proxies or offline replay harnesses.
#[derive(Debug, Clone)]
pub struct SecurityRequest<'a> {
    pub method: &'a str,
    pub host: &'a str,
    pub authority: &'a str,
    pub path: &'a str,
    pub query: &'a str,
    pub remote_addr: &'a str,
    pub headers: &'a http::HeaderMap,
    pub version: http::Version,
    pub https: bool,
    pub trusted_https: bool,
    pub body: Option<&'a [u8]>,
    /// True when the transport layer truncated the captured body prefix at its inspection limit.
    pub body_truncated_by_proxy: bool,
    /// Cookie names owned by the proxy/gateway (e.g. PoW/site-auth cookies) that should not trigger CSRF checks.
    pub ignored_cookie_names: &'a [&'a str],
}

impl<'a> SecurityRequest<'a> {
    /// Returns the HTTP version string expected by signature engines such as `zentinel-modsec`.
    pub fn protocol_str(&self) -> &'static str {
        match self.version {
            http::Version::HTTP_3 => "HTTP/3",
            http::Version::HTTP_2 => "HTTP/2.0",
            http::Version::HTTP_10 => "HTTP/1.0",
            _ => "HTTP/1.1",
        }
    }

    /// Formats `path` + `?query` if `query` is non-empty.
    pub fn full_uri(&self) -> String {
        if self.query.is_empty() {
            self.path.to_owned()
        } else {
            format!("{}?{}", self.path, self.query)
        }
    }
}

/// Inspection stage requested by the caller.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InspectionPhase {
    HeadersOnly,
    FullRequest,
}

/// Declared request-inspection capability for a route or policy (§10.3).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InspectionCapability {
    HeadersOnly,
    #[default]
    BufferedFull,
    RestrictedOrUnsupported,
}

impl InspectionCapability {
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::HeadersOnly => "headers_only",
            Self::BufferedFull => "buffered_full",
            Self::RestrictedOrUnsupported => "restricted_or_unsupported",
        }
    }
}
