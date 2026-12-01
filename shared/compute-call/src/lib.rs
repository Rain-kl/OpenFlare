use base64::{engine::general_purpose::URL_SAFE_NO_PAD, Engine};
use http::{HeaderMap, HeaderValue, Method, Request};
use ring::{
    hmac,
    signature::{Ed25519KeyPair, KeyPair, UnparsedPublicKey, ED25519},
};
use std::time::{SystemTime, UNIX_EPOCH};

pub const CAPABILITY: &str = "compute-ingress-v1";
pub const SERVICE_TYPE: &str = "compute_ingress";
pub const GRANT_HEADER: &str = "x-openflare-compute-grant";
pub const DEPLOYMENT_HEADER: &str = "x-openflare-compute-deployment";
pub const TUNNEL_HEADER: &str = "x-openflare-tunnel-id";
pub const NODE_HEADER: &str = "x-openflare-compute-node";
pub const MAX_BODY_BYTES: usize = 1 << 20;
pub const PROBE_PATH: &str = "/.well-known/openflare/compute-probe";
pub const PROBE_REPLY_HEADER: &str = "x-openflare-compute-probe";
const MAX_GRANT_LIFETIME: u64 = 120;
const DIRECT_KEY_CONTEXT: &[u8] = b"openflare:compute-direct:v1";

#[derive(Clone, Debug, PartialEq, Eq)]
enum Audience {
    Tunnel(u64),
    Direct,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Verifier {
    audience: Audience,
    public_key: [u8; 32],
}

impl Verifier {
    pub fn new(tunnel_id: u64, encoded_key: &str) -> Option<Self> {
        if tunnel_id == 0 || encoded_key.len() != 43 {
            return None;
        }
        Some(Self {
            audience: Audience::Tunnel(tunnel_id),
            public_key: URL_SAFE_NO_PAD.decode(encoded_key).ok()?.try_into().ok()?,
        })
    }

    pub fn direct(token: &str) -> Option<Self> {
        let key = hmac::Key::new(hmac::HMAC_SHA256, token.as_bytes());
        let seed = hmac::sign(&key, DIRECT_KEY_CONTEXT);
        let signer = Ed25519KeyPair::from_seed_unchecked(seed.as_ref()).ok()?;
        Some(Self {
            audience: Audience::Direct,
            public_key: signer.public_key().as_ref().try_into().ok()?,
        })
    }

    pub fn authorize(&self, headers: &HeaderMap) -> Option<u64> {
        self.authorize_for(headers, false)
    }

    pub fn authorize_probe<B>(&self, request: &Request<B>) -> Option<u64> {
        let headers = request.headers();
        if !is_probe(request)
            || headers.contains_key(http::header::TRANSFER_ENCODING)
            || headers.get_all(http::header::CONTENT_LENGTH).iter().count() > 1
            || headers
                .get(http::header::CONTENT_LENGTH)
                .is_some_and(|value| value != "0")
        {
            return None;
        }
        self.authorize_for(headers, true)
    }

    pub fn authorize_request<B>(&self, request: &Request<B>) -> Option<u64> {
        if is_probe(request) {
            self.authorize_probe(request)
        } else {
            self.authorize(request.headers())
        }
    }

    fn authorize_for(&self, headers: &HeaderMap, probe: bool) -> Option<u64> {
        let (audience, purpose) = match self.audience {
            Audience::Tunnel(expected) => {
                let actual = single_header(headers, TUNNEL_HEADER)?
                    .to_str()
                    .ok()?
                    .parse::<u64>()
                    .ok()?;
                if actual != expected {
                    return None;
                }
                (
                    expected,
                    if probe {
                        "of-compute-probe-v1"
                    } else {
                        "of-compute-v1"
                    },
                )
            }
            Audience::Direct => {
                let node = single_header(headers, NODE_HEADER)?
                    .to_str()
                    .ok()?
                    .parse()
                    .ok()?;
                (
                    node,
                    if probe {
                        "of-compute-direct-probe-v1"
                    } else {
                        "of-compute-direct-v1"
                    },
                )
            }
        };
        let deployment = single_header(headers, DEPLOYMENT_HEADER)?.to_str().ok()?;
        let grant = single_header(headers, GRANT_HEADER)?.to_str().ok()?;
        let now = SystemTime::now().duration_since(UNIX_EPOCH).ok()?.as_secs();
        self.verify(audience, deployment, grant, now, purpose, probe)
    }

    fn verify(
        &self,
        audience: u64,
        deployment_header: &str,
        grant: &str,
        now: u64,
        purpose: &str,
        probe: bool,
    ) -> Option<u64> {
        if grant.len() > 208 || audience == 0 {
            return None;
        }
        let (message, signature) = grant.split_once('.')?;
        let mut fields = message.split(':');
        if fields.next()? != purpose {
            return None;
        }
        let recipient = fields.next()?.parse::<u64>().ok()?;
        let deployment = fields.next()?;
        let deployment_id = deployment.parse::<u64>().ok()?;
        let caller_id = fields.next()?.parse::<u64>().ok()?;
        let expiry = fields.next()?.parse::<u64>().ok()?;
        if fields.next().is_some()
            || recipient != audience
            || deployment != deployment_header
            || (deployment_id == 0 && !probe)
            || caller_id == 0
            || expiry <= now
            || expiry - now > MAX_GRANT_LIFETIME
        {
            return None;
        }
        let mut decoded = [0; 64];
        if URL_SAFE_NO_PAD.decode_slice(signature, &mut decoded).ok()? != decoded.len() {
            return None;
        }
        UnparsedPublicKey::new(&ED25519, &self.public_key)
            .verify(message.as_bytes(), &decoded)
            .ok()?;
        Some(deployment_id)
    }
}

pub fn has_call_headers(headers: &HeaderMap) -> bool {
    headers.contains_key(GRANT_HEADER) || headers.contains_key(DEPLOYMENT_HEADER)
}

pub fn is_probe<B>(request: &Request<B>) -> bool {
    request.method() == Method::HEAD
        && request
            .uri()
            .path_and_query()
            .is_some_and(|uri| uri.as_str() == PROBE_PATH)
        && single_header(request.headers(), GRANT_HEADER).is_some_and(|value| {
            value.as_bytes().starts_with(b"of-compute-probe-v1:")
                || value.as_bytes().starts_with(b"of-compute-direct-probe-v1:")
        })
}

fn single_header<'a>(headers: &'a HeaderMap, name: &str) -> Option<&'a HeaderValue> {
    let mut values = headers.get_all(name).into_iter();
    let value = values.next()?;
    values.next().is_none().then_some(value)
}
#[cfg(feature = "control")]
pub mod control;
#[cfg(feature = "stream")]
pub mod stream;
