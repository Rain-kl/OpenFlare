//! Extensions for the HTTP/3 protocol.

use std::str::FromStr;

/// Preserves a non-HTTP `:scheme` when a request has no authority.
///
/// `http::Uri` cannot represent an absolute URI with a scheme and a path but
/// no authority. The H3 decoder stores the scheme here rather than inventing
/// an authority or treating a valid RFC 9114 request as malformed. Consumers
/// must inspect this extension before interpreting the path-only URI.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AuthoritylessScheme(pub http::uri::Scheme);

/// Preserves an empty `:path` for a non-HTTP URI scheme.
///
/// `http::Uri` cannot represent an empty path in the path-only request
/// target used by HTTP/3, so a placeholder `/` is accompanied by this
/// marker. Encoders must restore the empty wire value instead of `/`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct EmptyTargetPath;

/// Describes the `:protocol` pseudo-header for extended connect
///
/// See: <https://www.rfc-editor.org/rfc/rfc8441#section-4>
#[derive(Copy, PartialEq, Debug, Clone)]
pub struct Protocol(ProtocolInner);

impl Protocol {
    /// WebTransport protocol
    pub const WEB_TRANSPORT: Protocol = Protocol(ProtocolInner::WebTransport);
    /// RFC 9298 protocol
    pub const CONNECT_UDP: Protocol = Protocol(ProtocolInner::ConnectUdp);

    /// Return a &str representation of the `:protocol` pseudo-header value
    #[inline]
    pub fn as_str(&self) -> &str {
        match self.0 {
            ProtocolInner::WebTransport => "webtransport",
            ProtocolInner::ConnectUdp => "connect-udp",
        }
    }
}

#[derive(Copy, PartialEq, Debug, Clone)]
enum ProtocolInner {
    WebTransport,
    ConnectUdp,
}

/// Error when parsing the protocol
pub struct InvalidProtocol;

impl FromStr for Protocol {
    type Err = InvalidProtocol;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        match s {
            "webtransport" => Ok(Self(ProtocolInner::WebTransport)),
            "connect-udp" => Ok(Self(ProtocolInner::ConnectUdp)),
            _ => Err(InvalidProtocol),
        }
    }
}
