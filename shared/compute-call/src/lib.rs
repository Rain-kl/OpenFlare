use base64::{engine::general_purpose::URL_SAFE_NO_PAD, Engine};
use http::{HeaderMap, HeaderValue};
use ring::signature::{UnparsedPublicKey, ED25519};
use std::time::{SystemTime, UNIX_EPOCH};

pub const CAPABILITY: &str = "compute-ingress-v1";
pub const SERVICE_TYPE: &str = "compute_ingress";
pub const GRANT_HEADER: &str = "x-openflare-compute-grant";
pub const DEPLOYMENT_HEADER: &str = "x-openflare-compute-deployment";
pub const TUNNEL_HEADER: &str = "x-openflare-tunnel-id";
pub const MAX_BODY_BYTES: usize = 1 << 20;
const MAX_GRANT_LIFETIME: u64 = 120;

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Verifier {
    tunnel_id: u64,
    public_key: [u8; 32],
}

impl Verifier {
    pub fn new(tunnel_id: u64, encoded_key: &str) -> Option<Self> {
        if tunnel_id == 0 || encoded_key.len() != 43 {
            return None;
        }
        Some(Self {
            tunnel_id,
            public_key: URL_SAFE_NO_PAD.decode(encoded_key).ok()?.try_into().ok()?,
        })
    }

    pub fn authorize(&self, headers: &HeaderMap) -> Option<u64> {
        let tunnel_id = single_header(headers, TUNNEL_HEADER)?.to_str().ok()?;
        if tunnel_id.parse::<u64>().ok()? != self.tunnel_id {
            return None;
        }
        let deployment = single_header(headers, DEPLOYMENT_HEADER)?.to_str().ok()?;
        let grant = single_header(headers, GRANT_HEADER)?.to_str().ok()?;
        let now = SystemTime::now().duration_since(UNIX_EPOCH).ok()?.as_secs();
        self.verify(deployment, grant, now)
    }

    fn verify(&self, deployment_header: &str, grant: &str, now: u64) -> Option<u64> {
        if grant.len() > 208 {
            return None;
        }
        let (message, signature) = grant.split_once('.')?;
        let mut fields = message.split(':');
        if fields.next()? != "of-compute-v1" {
            return None;
        }
        let tunnel_id = fields.next()?.parse::<u64>().ok()?;
        let deployment = fields.next()?;
        let deployment_id = deployment.parse::<u64>().ok()?;
        let caller_id = fields.next()?.parse::<u64>().ok()?;
        let expiry = fields.next()?.parse::<u64>().ok()?;
        if fields.next().is_some()
            || tunnel_id != self.tunnel_id
            || deployment != deployment_header
            || deployment_id == 0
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

fn single_header<'a>(headers: &'a HeaderMap, name: &str) -> Option<&'a HeaderValue> {
    let mut values = headers.get_all(name).into_iter();
    let value = values.next()?;
    values.next().is_none().then_some(value)
}
