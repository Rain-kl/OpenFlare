use std::{
    convert::TryFrom,
    fmt,
    iter::{IntoIterator, Iterator},
    str::FromStr,
};

use http::{
    header::{self, HeaderName, HeaderValue},
    uri::{self, Authority, Parts, PathAndQuery, Scheme, Uri},
    Extensions, HeaderMap, Method, StatusCode,
};

use crate::{
    ext::{AuthoritylessScheme, EmptyTargetPath, Protocol},
    qpack::HeaderField,
};

#[derive(Debug)]
#[cfg_attr(test, derive(PartialEq, Clone))]
pub struct Header {
    pseudo: Pseudo,
    fields: HeaderMap,
}

#[allow(clippy::len_without_is_empty)]
impl Header {
    /// Creates a new `Header` frame data suitable for sending a request
    pub fn request(
        method: Method,
        uri: Uri,
        fields: HeaderMap,
        ext: Extensions,
    ) -> Result<Self, HeaderError> {
        // RFC 9114 §4.4 basic CONNECT has an authority-form target with
        // host:port. It cannot be synthesized from a Host field alone.
        if method == Method::CONNECT {
            let authority = uri.authority().ok_or(HeaderError::MissingAuthority)?;
            if ext.get::<Protocol>().is_none() && authority.port().is_none() {
                return Err(HeaderError::InvalidHeaderValue(
                    "CONNECT :authority requires host:port".into(),
                ));
            }
        }
        // A non-HTTP scheme without authority is valid in HTTP/3, but cannot
        // be represented in http::Uri; the application must preserve its
        // original value in the typed extension instead.
        if ext.get::<AuthoritylessScheme>().is_some()
            && (uri.scheme().is_some() || uri.authority().is_some())
        {
            return Err(HeaderError::InvalidHeaderValue(
                "authority-less scheme extension conflicts with URI".into(),
            ));
        }
        let requested_scheme = ext
            .get::<AuthoritylessScheme>()
            .map(|original| &original.0)
            .or_else(|| uri.scheme());
        let scheme_requires_authority = requested_scheme
            .is_none_or(|scheme| scheme == &Scheme::HTTP || scheme == &Scheme::HTTPS);
        if ext.get::<EmptyTargetPath>().is_some()
            && (scheme_requires_authority
                || method == Method::CONNECT
                || uri.path() != "/"
                || uri.query().is_some())
        {
            return Err(HeaderError::InvalidHeaderValue(
                "empty :path marker requires a non-HTTP URI with placeholder /".into(),
            ));
        }
        if (scheme_requires_authority || method == Method::CONNECT)
            && uri.authority().is_some_and(|a| a.as_str().contains('@'))
        {
            return Err(HeaderError::InvalidHeaderValue(
                "userinfo is not valid in HTTP/3 :authority".into(),
            ));
        }
        match (uri.authority(), fields.get("host")) {
            (None, None) if scheme_requires_authority => Err(HeaderError::MissingAuthority),
            (Some(a), Some(h)) if a.as_str() != h => Err(HeaderError::ContradictedAuthority),
            _ => Ok(Self {
                pseudo: Pseudo::request(method, uri, ext),
                fields,
            }),
        }
    }

    pub fn response(status: StatusCode, fields: HeaderMap) -> Self {
        Self {
            pseudo: Pseudo::response(status),
            fields,
        }
    }

    pub fn trailer(fields: HeaderMap) -> Self {
        Self {
            //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3
            //# Pseudo-header fields MUST NOT appear in trailer
            //# sections.
            pseudo: Pseudo::default(),
            fields,
        }
    }

    pub fn into_request_parts(
        self,
    ) -> Result<
        (
            Method,
            Uri,
            Option<Protocol>,
            Option<AuthoritylessScheme>,
            Option<EmptyTargetPath>,
            HeaderMap,
        ),
        HeaderError,
    > {
        if self.pseudo.status.is_some() {
            return Err(HeaderError::InvalidHeaderName(
                ":status is not permitted in a request".into(),
            ));
        }
        if self.pseudo.protocol.is_some() && self.pseudo.method != Some(Method::CONNECT) {
            return Err(HeaderError::InvalidHeaderName(
                ":protocol requires CONNECT".into(),
            ));
        }

        let method = self
            .pseudo
            .method
            .clone()
            .ok_or(HeaderError::MissingMethod)?;
        // RFC 9114 §§4.3.1, 4.4: plain CONNECT omits :scheme/:path and
        // requires a host:port in :authority. Extended CONNECT (RFC 9220)
        // has :protocol and keeps :scheme/:path.
        let basic_connect = method == Method::CONNECT && self.pseudo.protocol.is_none();
        if basic_connect {
            if self.pseudo.scheme.is_some() || self.pseudo.path.is_some() {
                return Err(HeaderError::InvalidHeaderName(
                    "basic CONNECT must omit :scheme and :path".into(),
                ));
            }
            if !self
                .pseudo
                .authority
                .as_ref()
                .is_some_and(|authority| authority.port().is_some())
            {
                return Err(HeaderError::InvalidHeaderValue(
                    "CONNECT :authority requires host:port".into(),
                ));
            }
        } else if self.pseudo.scheme.is_none() || self.pseudo.path.is_none() {
            return Err(HeaderError::InvalidHeaderName(
                "request must include :scheme and :path".into(),
            ));
        }

        let requires_authority = method == Method::CONNECT
            || self
                .pseudo
                .scheme
                .as_ref()
                .is_some_and(|scheme| scheme == &Scheme::HTTP || scheme == &Scheme::HTTPS);
        if requires_authority && self.pseudo.path_empty {
            return Err(HeaderError::InvalidHeaderValue(
                ":path must not be empty for HTTP(S) or CONNECT".into(),
            ));
        }
        if requires_authority
            && self
                .pseudo
                .authority
                .as_ref()
                .is_some_and(|a| a.as_str().contains('@'))
        {
            return Err(HeaderError::InvalidHeaderValue(
                "userinfo is not valid in HTTP/3 :authority".into(),
            ));
        }
        let path_only_scheme = !requires_authority
            && self.pseudo.authority.is_none()
            && self.fields.get("host").is_none();
        let authorityless_scheme = if path_only_scheme {
            self.pseudo.scheme.clone().map(AuthoritylessScheme)
        } else {
            None
        };
        let empty_target_path = self.pseudo.path_empty.then_some(EmptyTargetPath);
        let mut uri = Uri::builder();

        if let Some(path) = self.pseudo.path {
            uri = uri.path_and_query(path.as_str().as_bytes());
        }

        if !path_only_scheme {
            if let Some(scheme) = self.pseudo.scheme {
                uri = uri.scheme(scheme.as_str().as_bytes());
            }
        }

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //# If the :scheme pseudo-header field identifies a scheme that has a
        //# mandatory authority component (including "http" and "https"), the
        //# request MUST contain either an :authority pseudo-header field or a
        //# Host header field.

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=TODO
        //# If the scheme does not have a mandatory authority component and none
        //# is provided in the request target, the request MUST NOT contain the
        //# :authority pseudo-header or Host header fields.
        match (self.pseudo.authority, self.fields.get("host")) {
            (None, None) if requires_authority => return Err(HeaderError::MissingAuthority),
            (None, None) => (),
            (Some(a), None) => uri = uri.authority(a.as_str().as_bytes()),
            (None, Some(h)) => uri = uri.authority(h.as_bytes()),
            //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
            //# If both fields are present, they MUST contain the same value.
            (Some(a), Some(h)) if a.as_str() != h => {
                return Err(HeaderError::ContradictedAuthority)
            }
            (Some(_), Some(h)) => uri = uri.authority(h.as_bytes()),
        }

        Ok((
            method,
            // When empty host field is built into an uri it fails
            //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
            //# If these fields are present, they MUST NOT be
            //# empty.
            uri.build().map_err(HeaderError::InvalidRequest)?,
            self.pseudo.protocol,
            authorityless_scheme,
            empty_target_path,
            self.fields,
        ))
    }

    pub fn into_response_parts(self) -> Result<(StatusCode, HeaderMap), HeaderError> {
        if self.pseudo.method.is_some()
            || self.pseudo.scheme.is_some()
            || self.pseudo.authority.is_some()
            || self.pseudo.path.is_some()
            || self.pseudo.protocol.is_some()
        {
            return Err(HeaderError::InvalidHeaderName(
                "request pseudo-header in response".into(),
            ));
        }
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.2
        //= type=implication
        //# For responses, a single ":status" pseudo-header field is defined that
        //# carries the HTTP status code; see Section 15 of [HTTP].  This pseudo-
        //# header field MUST be included in all responses; otherwise, the
        //# response is malformed (see Section 4.1.2).
        Ok((
            self.pseudo.status.ok_or(HeaderError::MissingStatus)?,
            self.fields,
        ))
    }

    pub fn into_fields(self) -> HeaderMap {
        self.fields
    }

    /// RFC 9114 §4.3: pseudo-header fields MUST NOT occur in trailers.
    pub fn into_trailers(self) -> Result<HeaderMap, HeaderError> {
        if self.pseudo.len != 0 {
            return Err(HeaderError::InvalidHeaderName(
                "pseudo-header in trailing fields".into(),
            ));
        }
        Ok(self.fields)
    }

    pub fn len(&self) -> usize {
        self.pseudo.len() + self.fields.len()
    }

    pub fn size(&self) -> usize {
        self.pseudo.len() + self.fields.len()
    }

    #[cfg(test)]
    pub(crate) fn authory_mut(&mut self) -> &mut Option<Authority> {
        &mut self.pseudo.authority
    }
}

impl IntoIterator for Header {
    type Item = HeaderField;
    type IntoIter = HeaderIter;
    fn into_iter(self) -> Self::IntoIter {
        HeaderIter {
            pseudo: Some(self.pseudo),
            last_header_name: None,
            fields: self.fields.into_iter(),
        }
    }
}

pub struct HeaderIter {
    pseudo: Option<Pseudo>,
    last_header_name: Option<HeaderName>,
    fields: header::IntoIter<HeaderValue>,
}

impl Iterator for HeaderIter {
    type Item = HeaderField;

    fn next(&mut self) -> Option<Self::Item> {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3
        //# All pseudo-header fields MUST appear in the header section before
        //# regular header fields.
        if let Some(ref mut pseudo) = self.pseudo {
            if let Some(method) = pseudo.method.take() {
                return Some((":method", method.as_str()).into());
            }

            if let Some(scheme) = pseudo.scheme.take() {
                return Some((":scheme", scheme.as_str().as_bytes()).into());
            }

            if let Some(authority) = pseudo.authority.take() {
                return Some((":authority", authority.as_str().as_bytes()).into());
            }

            if let Some(path) = pseudo.path.take() {
                if pseudo.path_empty {
                    return Some((":path", b"").into());
                }
                return Some((":path", path.as_str().as_bytes()).into());
            }

            if let Some(status) = pseudo.status.take() {
                return Some((":status", status.as_str()).into());
            }

            if let Some(protocol) = pseudo.protocol.take() {
                return Some((":protocol", protocol.as_str().as_bytes()).into());
            }
        }

        self.pseudo = None;

        for (new_header_name, header_value) in self.fields.by_ref() {
            if let Some(new) = new_header_name {
                self.last_header_name = Some(new);
            }
            if let (Some(ref n), v) = (&self.last_header_name, header_value) {
                return Some((n.as_str(), v.as_bytes()).into());
            }
        }

        None
    }
}

impl TryFrom<Vec<HeaderField>> for Header {
    type Error = HeaderError;
    fn try_from(headers: Vec<HeaderField>) -> Result<Self, Self::Error> {
        let mut fields = HeaderMap::with_capacity(headers.len());
        let mut pseudo = Pseudo::default();
        let mut regular_fields_started = false;

        for field in headers.into_iter() {
            let (name, value) = field.into_inner();
            let parsed = Field::parse(name, value)?;
            if !matches!(&parsed, Field::Header(_)) && regular_fields_started {
                return Err(HeaderError::InvalidHeaderName(
                    "pseudo-header after regular fields".into(),
                ));
            }
            match parsed {
                Field::Method(value) => {
                    if pseudo.method.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName("duplicate :method".into()));
                    }
                    pseudo.len += 1;
                }
                Field::Scheme(value) => {
                    if pseudo.scheme.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName("duplicate :scheme".into()));
                    }
                    pseudo.len += 1;
                }
                Field::Authority(value) => {
                    if pseudo.authority.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName(
                            "duplicate :authority".into(),
                        ));
                    }
                    pseudo.len += 1;
                }
                Field::Path(value) => {
                    if pseudo.path.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName("duplicate :path".into()));
                    }
                    pseudo.len += 1;
                }
                Field::EmptyPath => {
                    if pseudo
                        .path
                        .replace(PathAndQuery::from_static("/"))
                        .is_some()
                    {
                        return Err(HeaderError::InvalidHeaderName("duplicate :path".into()));
                    }
                    pseudo.path_empty = true;
                    pseudo.len += 1;
                }
                Field::Status(value) => {
                    if pseudo.status.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName("duplicate :status".into()));
                    }
                    pseudo.len += 1;
                }
                Field::Protocol(value) => {
                    if pseudo.protocol.replace(value).is_some() {
                        return Err(HeaderError::InvalidHeaderName("duplicate :protocol".into()));
                    }
                    pseudo.len += 1;
                }
                Field::Header((name, value)) => {
                    regular_fields_started = true;
                    fields.append(name, value);
                }
            }
        }

        Ok(Header { pseudo, fields })
    }
}

enum Field {
    Method(Method),
    Scheme(Scheme),
    Authority(Authority),
    Path(PathAndQuery),
    EmptyPath,
    Status(StatusCode),
    Protocol(Protocol),
    Header((HeaderName, HeaderValue)),
}

impl Field {
    fn parse<N, V>(name: N, value: V) -> Result<Self, HeaderError>
    where
        N: AsRef<[u8]>,
        V: AsRef<[u8]>,
    {
        let name = name.as_ref();
        if name.is_empty() {
            return Err(HeaderError::InvalidHeaderName("name is empty".into()));
        }

        //= https://www.rfc-editor.org/rfc/rfc9114#section-10.3
        //# Requests or responses containing invalid field names MUST be treated
        //# as malformed.

        //= https://www.rfc-editor.org/rfc/rfc9114#section-10.3
        //# Any request or response that contains a
        //# character not permitted in a field value MUST be treated as
        //# malformed.

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.2
        //= type=implication
        //# A request or
        //# response containing uppercase characters in field names MUST be
        //# treated as malformed.

        if name[0] != b':' {
            // RFC 9114 §4.2 forbids HTTP/1.x connection-specific fields.
            if [
                b"connection".as_slice(),
                b"keep-alive",
                b"proxy-connection",
                b"transfer-encoding",
                b"upgrade",
            ]
            .contains(&name)
                || (name == b"te" && !value.as_ref().eq_ignore_ascii_case(b"trailers"))
            {
                return Err(HeaderError::invalid_name(name));
            }
            return Ok(Field::Header((
                HeaderName::from_lowercase(name).map_err(|_| HeaderError::invalid_name(name))?,
                HeaderValue::from_bytes(value.as_ref())
                    .map_err(|_| HeaderError::invalid_value(name, value))?,
            )));
        }

        Ok(match name {
            b":scheme" if value.as_ref().is_empty() => {
                // RFC 3986 §3.1 requires a nonempty scheme; http::uri::Scheme
                // otherwise accepts an empty string as a parsed value.
                return Err(HeaderError::invalid_value(name, value));
            }
            b":scheme" => Field::Scheme(try_value(name, value)?),
            //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
            //# If these fields are present, they MUST NOT be
            //# empty.
            b":authority" => Field::Authority(try_value(name, value)?),
            b":path" if value.as_ref().is_empty() => Field::EmptyPath,
            b":path" => Field::Path(try_value(name, value)?),
            b":method" => Field::Method(
                Method::from_bytes(value.as_ref())
                    .map_err(|_| HeaderError::invalid_value(name, value))?,
            ),
            b":status" => Field::Status(
                StatusCode::from_bytes(value.as_ref())
                    .map_err(|_| HeaderError::invalid_value(name, value))?,
            ),
            b":protocol" => Field::Protocol(try_value(name, value)?),
            _ => return Err(HeaderError::invalid_name(name)),
        })
    }
}

fn try_value<N, V, R>(name: N, value: V) -> Result<R, HeaderError>
where
    N: AsRef<[u8]>,
    V: AsRef<[u8]>,
    R: FromStr,
{
    let (name, value) = (name.as_ref(), value.as_ref());
    let s = std::str::from_utf8(value).map_err(|_| HeaderError::invalid_value(name, value))?;
    R::from_str(s).map_err(|_| HeaderError::invalid_value(name, value))
}

/// Pseudo-header fields have the same purpose as data from the first line of HTTP/1.X,
/// but are conveyed along with other headers. For example ':method' and ':path' in a
/// request, and ':status' in a response. They must be placed before all other fields,
/// start with ':', and be lowercase.
/// See RFC7540 section 8.1.2.1. for more details.
#[derive(Debug, Default)]
#[cfg_attr(test, derive(PartialEq, Clone))]
struct Pseudo {
    //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3
    //= type=implication
    //# Endpoints MUST NOT
    //# generate pseudo-header fields other than those defined in this
    //# document.

    // Request
    method: Option<Method>,
    scheme: Option<Scheme>,
    authority: Option<Authority>,
    path: Option<PathAndQuery>,
    path_empty: bool,

    // Response
    status: Option<StatusCode>,

    protocol: Option<Protocol>,

    len: usize,
}

#[allow(clippy::len_without_is_empty)]
impl Pseudo {
    fn request(method: Method, uri: Uri, ext: Extensions) -> Self {
        let Parts {
            scheme,
            authority,
            path_and_query,
            ..
        } = uri::Parts::from(uri);
        let scheme = scheme.or_else(|| {
            ext.get::<AuthoritylessScheme>()
                .map(|original| original.0.clone())
        });

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=implication
        //# This pseudo-header field MUST NOT be empty for "http" or "https"
        //# URIs; "http" or "https" URIs that do not contain a path component
        //# MUST include a value of / (ASCII 0x2f).
        let path = path_and_query.map_or_else(
            || PathAndQuery::from_static("/"),
            |path| {
                if path.path().is_empty() && method != Method::OPTIONS {
                    PathAndQuery::from_static("/")
                } else {
                    path
                }
            },
        );

        // If the method is connect, the `:protocol` pseudo-header MAY be defined
        //
        // See: [https://www.rfc-editor.org/rfc/rfc8441#section-4]
        let protocol = if method == Method::CONNECT {
            ext.get::<Protocol>().copied()
        } else {
            None
        };
        let empty_path = ext.get::<EmptyTargetPath>().is_some();

        let basic_connect = method == Method::CONNECT && protocol.is_none();
        let (scheme, path) = if basic_connect {
            (None, None)
        } else {
            (Some(scheme.unwrap_or(Scheme::HTTPS)), Some(path))
        };
        let len = 1
            + scheme.is_some() as usize
            + path.is_some() as usize
            + authority.is_some() as usize
            + protocol.is_some() as usize;

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3
        //= type=implication
        //# Pseudo-header fields defined for requests MUST NOT appear
        //# in responses; pseudo-header fields defined for responses MUST NOT
        //# appear in requests.

        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=implication
        //# All HTTP/3 requests MUST include exactly one value for the :method,
        //# :scheme, and :path pseudo-header fields, unless the request is a
        //# CONNECT request; see Section 4.4.
        Self {
            method: Some(method),
            scheme,
            authority,
            path,
            path_empty: empty_path,
            status: None,
            protocol,
            len,
        }
    }

    fn response(status: StatusCode) -> Self {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3
        //= type=implication
        //# Pseudo-header fields defined for requests MUST NOT appear
        //# in responses; pseudo-header fields defined for responses MUST NOT
        //# appear in requests.
        Pseudo {
            method: None,
            scheme: None,
            authority: None,
            path: None,
            path_empty: false,
            status: Some(status),
            len: 1,
            protocol: None,
        }
    }

    fn len(&self) -> usize {
        self.len
    }
}

#[derive(Debug)]
pub enum HeaderError {
    InvalidHeaderName(String),
    InvalidHeaderValue(String),
    InvalidRequest(http::Error),
    MissingMethod,
    MissingStatus,
    MissingAuthority,
    ContradictedAuthority,
}

impl HeaderError {
    fn invalid_name<N>(name: N) -> Self
    where
        N: AsRef<[u8]>,
    {
        HeaderError::InvalidHeaderName(format!("{:?}", name.as_ref()))
    }

    fn invalid_value<N, V>(name: N, value: V) -> Self
    where
        N: AsRef<[u8]>,
        V: AsRef<[u8]>,
    {
        HeaderError::InvalidHeaderValue(format!(
            "{:?} {:?}",
            String::from_utf8_lossy(name.as_ref()),
            value.as_ref()
        ))
    }
}

impl std::error::Error for HeaderError {}

impl fmt::Display for HeaderError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            HeaderError::InvalidHeaderName(h) => write!(f, "invalid header name: {}", h),
            HeaderError::InvalidHeaderValue(v) => write!(f, "invalid header value: {}", v),
            HeaderError::InvalidRequest(r) => write!(f, "invalid request: {}", r),
            HeaderError::MissingMethod => write!(f, "missing method in request headers"),
            HeaderError::MissingStatus => write!(f, "missing status in response headers"),
            HeaderError::MissingAuthority => write!(f, "missing authority"),
            HeaderError::ContradictedAuthority => {
                write!(f, "uri and authority field are in contradiction")
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use assert_matches::assert_matches;

    #[test]
    fn rfc9114_rejects_duplicate_and_out_of_order_pseudo_headers() {
        for name in [b":method".as_slice(), b":scheme", b":path", b":authority"] {
            let mut fields: Vec<HeaderField> = vec![
                (b":method", b"GET").into(),
                (b":scheme", b"https").into(),
                (b":authority", b"example.test").into(),
                (b":path", b"/").into(),
            ];
            let value: &[u8] = match name {
                b":method" => b"GET",
                b":scheme" => b"https",
                b":path" => b"/",
                b":authority" => b"example.test",
                _ => unreachable!(),
            };
            fields.push((name, value).into());
            assert_matches!(
                Header::try_from(fields),
                Err(HeaderError::InvalidHeaderName(_))
            );
        }
        let fields = vec![
            (b":method", b"GET").into(),
            (b":authority", b"example.test").into(),
            (b"x-probe", b"1").into(),
            (b":path", b"/").into(),
        ];
        assert_matches!(
            Header::try_from(fields),
            Err(HeaderError::InvalidHeaderName(_))
        );
    }

    #[test]
    fn rfc9114_rejects_connection_specific_fields_and_invalid_te() {
        for forbidden in [
            b"connection".as_slice(),
            b"keep-alive",
            b"proxy-connection",
            b"transfer-encoding",
            b"upgrade",
            b"te",
        ] {
            let fields = vec![
                (b":method", b"GET").into(),
                (b":authority", b"example.test").into(),
                (forbidden, b"close").into(),
            ];
            assert_matches!(
                Header::try_from(fields),
                Err(HeaderError::InvalidHeaderName(_))
            );
        }
        let fields = vec![
            (b":method", b"GET").into(),
            (b":authority", b"example.test").into(),
            (b"te", b"trailers").into(),
        ];
        assert_matches!(Header::try_from(fields), Ok(_));
    }

    #[test]
    fn rfc9114_enforces_request_response_and_trailer_pseudo_boundaries() {
        let request_with_response_field = Header::try_from(vec![
            (b":method", b"GET").into(),
            (b":authority", b"example.test").into(),
            (b":status", b"200").into(),
        ])
        .unwrap();
        assert_matches!(
            request_with_response_field.into_request_parts(),
            Err(HeaderError::InvalidHeaderName(_))
        );
        let response_with_request_field =
            Header::try_from(vec![(b":status", b"200").into(), (b":path", b"/").into()]).unwrap();
        assert_matches!(
            response_with_request_field.into_response_parts(),
            Err(HeaderError::InvalidHeaderName(_))
        );
        let trailing_pseudo = Header::try_from(vec![(b":method", b"GET").into()]).unwrap();
        assert_matches!(
            trailing_pseudo.into_trailers(),
            Err(HeaderError::InvalidHeaderName(_))
        );
        let valid_trailers = Header::try_from(vec![(b"checksum", b"abc123").into()]).unwrap();
        assert_matches!(valid_trailers.into_trailers(), Ok(_));
    }

    #[test]
    fn rfc9114_rejects_empty_scheme_and_protocol_values() {
        let empty_scheme = vec![
            (b":method", b"GET").into(),
            (b":scheme", b"").into(),
            (b":authority", b"example.test").into(),
            (b":path", b"/").into(),
        ];
        assert_matches!(
            Header::try_from(empty_scheme),
            Err(HeaderError::InvalidHeaderValue(_))
        );

        let empty_protocol = vec![
            (b":method", b"CONNECT").into(),
            (b":scheme", b"https").into(),
            (b":authority", b"example.test:443").into(),
            (b":path", b"/tunnel").into(),
            (b":protocol", b"").into(),
        ];
        assert_matches!(
            Header::try_from(empty_protocol),
            Err(HeaderError::InvalidHeaderValue(_))
        );
    }

    #[test]
    fn rfc9114_authorityless_custom_scheme_accepts_empty_path() {
        let fields = vec![
            (b":method", b"GET").into(),
            (b":scheme", b"custom").into(),
            (b":path", b"").into(),
        ];
        let header = Header::try_from(fields).expect("valid non-HTTP request headers");
        let (method, uri, protocol, scheme, empty_path, headers) = header
            .into_request_parts()
            .expect("valid non-HTTP request target");
        assert_eq!(uri.path(), "/"); // http::Uri needs a placeholder.
        assert!(protocol.is_none());
        let mut ext = Extensions::new();
        ext.insert(scheme.expect("original scheme retained"));
        ext.insert(empty_path.expect("original empty :path retained"));
        let encoded = Header::request(method, uri, headers, ext).unwrap();
        let fields: Vec<_> = encoded.into_iter().collect();
        assert!(fields
            .iter()
            .any(|field| { field.name.as_ref() == b":path" && field.value.as_ref() == b"" }));
    }

    #[test]
    fn rfc9114_basic_connect_encodes_only_method_and_authority() {
        let uri = Uri::builder()
            .authority("example.test:443")
            .build()
            .unwrap();
        let header =
            Header::request(Method::CONNECT, uri, HeaderMap::new(), Extensions::new()).unwrap();
        let fields: Vec<_> = header.into_iter().collect();
        let names: Vec<_> = fields
            .iter()
            .map(|field: &HeaderField| field.name.as_ref())
            .collect();
        assert_eq!(names, [b":method".as_slice(), b":authority"]);
        assert!(Header::try_from(fields)
            .unwrap()
            .into_request_parts()
            .is_ok());
    }

    #[test]
    fn rfc9114_basic_connect_rejects_scheme_and_path() {
        let fields = vec![
            (b":method", b"CONNECT").into(),
            (b":scheme", b"https").into(),
            (b":authority", b"example.test:443").into(),
            (b":path", b"/").into(),
        ];
        assert_matches!(
            Header::try_from(fields).unwrap().into_request_parts(),
            Err(HeaderError::InvalidHeaderName(_))
        );
    }

    #[test]
    fn rfc9114_basic_connect_requires_authority_with_port() {
        for fields in [
            vec![
                (b":method", b"CONNECT").into(),
                (b":authority", b"example.test").into(),
            ],
            vec![
                (b":method", b"CONNECT").into(),
                (b"host", b"example.test:443").into(),
            ],
        ] {
            assert!(Header::try_from(fields)
                .unwrap()
                .into_request_parts()
                .is_err());
        }
    }

    #[test]
    fn rfc9114_non_connect_requires_scheme_and_path() {
        for fields in [
            vec![
                (b":method", b"GET").into(),
                (b":authority", b"example.test").into(),
                (b":path", b"/").into(),
            ],
            vec![
                (b":method", b"GET").into(),
                (b":scheme", b"https").into(),
                (b":authority", b"example.test").into(),
            ],
        ] {
            assert_matches!(
                Header::try_from(fields).unwrap().into_request_parts(),
                Err(HeaderError::InvalidHeaderName(_))
            );
        }
    }

    #[test]
    fn rfc9114_extended_connect_preserves_scheme_and_path() {
        let uri: Uri = "https://example.test:443/tunnel".parse().unwrap();
        let mut ext = Extensions::new();
        ext.insert(Protocol::CONNECT_UDP);
        let header = Header::request(Method::CONNECT, uri, HeaderMap::new(), ext).unwrap();
        let fields: Vec<_> = header.into_iter().collect();
        let names: Vec<_> = fields
            .iter()
            .map(|field: &HeaderField| field.name.as_ref())
            .collect();
        assert!(names.contains(&b":protocol".as_slice()));
        assert!(names.contains(&b":scheme".as_slice()));
        assert!(names.contains(&b":path".as_slice()));
        assert!(Header::try_from(fields)
            .unwrap()
            .into_request_parts()
            .is_ok());
    }

    #[test]
    fn rfc9114_non_http_scheme_can_omit_authority() {
        let fields = vec![
            (b":method", b"GET").into(),
            (b":scheme", b"custom").into(),
            (b":path", b"/resource").into(),
        ];
        let (method, uri, _, original, _, _) = Header::try_from(fields)
            .unwrap()
            .into_request_parts()
            .unwrap();
        assert_eq!(method, Method::GET);
        assert_eq!(uri.path(), "/resource");
        assert!(uri.scheme().is_none() && uri.authority().is_none());
        assert_eq!(original.unwrap().0.as_str(), "custom");
    }

    #[test]
    fn rfc9114_authorityless_scheme_round_trips_request_encoding() {
        let mut ext = Extensions::new();
        ext.insert(AuthoritylessScheme(Scheme::from_str("custom").unwrap()));
        let header = Header::request(
            Method::GET,
            Uri::from_static("/resource"),
            HeaderMap::new(),
            ext,
        )
        .unwrap();
        let fields: Vec<_> = header.into_iter().collect();
        assert!(fields
            .iter()
            .any(|f| f.name.as_ref() == b":scheme" && f.value.as_ref() == b"custom"));
        assert!(!fields.iter().any(|f| f.name.as_ref() == b":authority"));
        let (_method, _uri, _protocol, original, _empty_path, _headers) = Header::try_from(fields)
            .unwrap()
            .into_request_parts()
            .unwrap();
        assert_eq!(original.unwrap().0.as_str(), "custom");
    }

    #[test]
    fn rfc9114_http_scheme_rejects_empty_path_and_userinfo_authority() {
        let empty_path = vec![
            (b":method", b"GET").into(),
            (b":scheme", b"https").into(),
            (b":authority", b"example.test").into(),
            (b":path", b"").into(),
        ];
        assert!(Header::try_from(empty_path)
            .and_then(Header::into_request_parts)
            .is_err());

        let userinfo = vec![
            (b":method", b"GET").into(),
            (b":scheme", b"https").into(),
            (b":authority", b"alice@example.test").into(),
            (b":path", b"/").into(),
        ];
        assert!(Header::try_from(userinfo)
            .and_then(Header::into_request_parts)
            .is_err());
    }

    #[test]
    fn request_has_no_authority_nor_host() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If the :scheme pseudo-header field identifies a scheme that has a
        //# mandatory authority component (including "http" and "https"), the
        //# request MUST contain either an :authority pseudo-header field or a
        //# Host header field.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
        ])
        .unwrap();
        assert!(headers.pseudo.authority.is_none());
        assert_matches!(
            headers.into_request_parts(),
            Err(HeaderError::MissingAuthority)
        );
    }

    #[test]
    fn request_has_empty_authority() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If these fields are present, they MUST NOT be
        //# empty.
        assert_matches!(
            Header::try_from(vec![
                (b":method", Method::GET.as_str()).into(),
                (b":authority", b"").into(),
            ]),
            Err(HeaderError::InvalidHeaderValue(_))
        );
    }

    #[test]
    fn request_has_empty_host() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If these fields are present, they MUST NOT be
        //# empty.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
            (b"host", b"").into(),
        ])
        .unwrap();
        assert_matches!(
            headers.into_request_parts(),
            Err(HeaderError::InvalidRequest(_))
        );
    }

    #[test]
    fn request_has_authority() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If the :scheme pseudo-header field identifies a scheme that has a
        //# mandatory authority component (including "http" and "https"), the
        //# request MUST contain either an :authority pseudo-header field or a
        //# Host header field.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
            (b":authority", b"test.com").into(),
        ])
        .unwrap();
        assert_matches!(headers.into_request_parts(), Ok(_));
    }

    #[test]
    fn request_has_host() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If the :scheme pseudo-header field identifies a scheme that has a
        //# mandatory authority component (including "http" and "https"), the
        //# request MUST contain either an :authority pseudo-header field or a
        //# Host header field.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
            (b"host", b"test.com").into(),
        ])
        .unwrap();
        assert!(headers.pseudo.authority.is_none());
        assert_matches!(headers.into_request_parts(), Ok(_));
    }

    #[test]
    fn request_has_same_host_and_authority() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If both fields are present, they MUST contain the same value.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
            (b":authority", b"test.com").into(),
            (b"host", b"test.com").into(),
        ])
        .unwrap();
        assert_matches!(headers.into_request_parts(), Ok(_));
    }
    #[test]
    fn request_has_different_host_and_authority() {
        //= https://www.rfc-editor.org/rfc/rfc9114#section-4.3.1
        //= type=test
        //# If both fields are present, they MUST contain the same value.
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":scheme", b"https").into(),
            (b":path", b"/").into(),
            (b":authority", b"authority.com").into(),
            (b"host", b"host.com").into(),
        ])
        .unwrap();
        assert_matches!(
            headers.into_request_parts(),
            Err(HeaderError::ContradictedAuthority)
        );
    }

    #[test]
    fn preserves_duplicate_headers() {
        let headers = Header::try_from(vec![
            (b":method", Method::GET.as_str()).into(),
            (b":authority", b"test.com").into(),
            (b"set-cookie", b"foo=foo").into(),
            (b"set-cookie", b"bar=bar").into(),
            (b"other-header", b"other-header-value").into(),
        ])
        .unwrap();

        assert_eq!(
            headers
                .clone()
                .into_iter()
                .filter(|h| h.name.as_ref() == b"set-cookie")
                .collect::<Vec<_>>(),
            vec![
                HeaderField {
                    name: std::borrow::Cow::Borrowed(b"set-cookie"),
                    value: std::borrow::Cow::Borrowed(b"foo=foo")
                },
                HeaderField {
                    name: std::borrow::Cow::Borrowed(b"set-cookie"),
                    value: std::borrow::Cow::Borrowed(b"bar=bar")
                }
            ]
        );
        assert_eq!(
            headers
                .into_iter()
                .filter(|h| h.name.as_ref() == b"other-header")
                .collect::<Vec<_>>(),
            vec![HeaderField {
                name: std::borrow::Cow::Borrowed(b"other-header"),
                value: std::borrow::Cow::Borrowed(b"other-header-value")
            },]
        );
    }
}
