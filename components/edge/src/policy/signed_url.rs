use crate::config::has_path_traversal;
use crate::protocol::config::RouteSignedURLConfig;
use crate::proxy::cache::{normalize_match_path, path_prefix_matches};
use hmac::{Hmac, Mac};
use sha2::Sha256;

type HmacSha256 = Hmac<Sha256>;

pub fn requires_signed_url(cfg: &RouteSignedURLConfig, path: &str) -> bool {
    if !cfg.enabled {
        return false;
    }
    if cfg.paths.is_empty() {
        return true;
    }
    let decoded = super::percent_decode(path);
    let normalized_raw = normalize_match_path(path);
    let normalized_decoded = normalize_match_path(&decoded);
    cfg.paths.iter().any(|prefix| {
        path_prefix_matches(path, prefix)
            || (decoded != path && path_prefix_matches(&decoded, prefix))
            || path_prefix_matches(&normalized_raw, prefix)
            || path_prefix_matches(&normalized_decoded, prefix)
    })
}

pub(crate) fn query_name(name: &str) -> std::borrow::Cow<'_, str> {
    if name.contains(['%', '+']) {
        super::percent_decode(name).into()
    } else {
        name.into()
    }
}

pub fn verify_signed_url(
    cfg: &RouteSignedURLConfig,
    path: &str,
    query: Option<&str>,
    client_ip: &str,
    now_unix: u64,
) -> Result<(), &'static str> {
    if !cfg.enabled || cfg.secret.is_empty() || has_path_traversal(path) {
        return Err("signed_resource");
    }
    let sign_param = cfg.effective_sign_param();
    let expires_param = cfg.effective_expires_param();
    let mut sign_value: Option<&str> = None;
    let mut expires_value: Option<&str> = None;

    for pair in query.unwrap_or_default().split('&') {
        let (raw_name, value) = pair.split_once('=').unwrap_or((pair, ""));
        let slot = match query_name(raw_name).as_ref() {
            name if name == sign_param => &mut sign_value,
            name if name == expires_param => &mut expires_value,
            _ => continue,
        };
        if value.is_empty() || slot.replace(value).is_some() {
            return Err("signed_resource");
        }
    }

    let (Some(sig_hex), Some(exp_str)) = (sign_value, expires_value) else {
        return Err("signed_resource");
    };
    let expires: u64 = exp_str.parse().map_err(|_| "signed_resource")?;
    if now_unix > expires.saturating_add(u64::from(cfg.clock_skew_sec)) {
        return Err("signed_resource");
    }
    let sig_bytes = hex::decode(sig_hex).map_err(|_| "signed_resource")?;
    if sig_bytes.len() != 32 {
        return Err("signed_resource");
    }

    let mut mac =
        HmacSha256::new_from_slice(cfg.secret.as_bytes()).map_err(|_| "signed_resource")?;
    mac.update(path.as_bytes());
    mac.update(b"\n");
    mac.update(exp_str.as_bytes());
    if cfg.bind_client_ip {
        mac.update(b"\n");
        mac.update(client_ip.as_bytes());
    }
    mac.verify_slice(&sig_bytes).map_err(|_| "signed_resource")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sign(secret: &str, path: &str, expires: u64, client_ip: Option<&str>) -> String {
        let mut mac = HmacSha256::new_from_slice(secret.as_bytes()).unwrap();
        mac.update(path.as_bytes());
        mac.update(b"\n");
        mac.update(expires.to_string().as_bytes());
        if let Some(ip) = client_ip {
            mac.update(b"\n");
            mac.update(ip.as_bytes());
        }
        hex::encode(mac.finalize().into_bytes())
    }

    #[test]
    fn verifies_hmac_expiry_ip_binding_and_rejects_traversal_and_duplicates() {
        let secret = "0123456789abcdef0123456789abcdef";
        let cfg = RouteSignedURLConfig {
            enabled: true,
            secret: secret.into(),
            paths: vec!["/downloads/".into()],
            sign_param: "sign".into(),
            expires_param: "expires".into(),
            bind_client_ip: true,
            clock_skew_sec: 30,
        };
        assert!(requires_signed_url(&cfg, "/downloads/file.zip"));
        assert!(requires_signed_url(&cfg, "//downloads/file.zip"));
        assert!(requires_signed_url(&cfg, "/a/../downloads/file.zip"));
        assert!(!requires_signed_url(&cfg, "/public/logo.png"));

        let sig = sign(secret, "/downloads/file.zip", 1000, Some("203.0.113.5"));
        let q = format!("v=1&expires=1000&sign={sig}");
        assert!(
            verify_signed_url(&cfg, "/downloads/file.zip", Some(&q), "203.0.113.5", 1020).is_ok()
        );
        // Within clock skew passes; past clock skew fails.
        assert!(
            verify_signed_url(&cfg, "/downloads/file.zip", Some(&q), "203.0.113.5", 1030).is_ok()
        );
        assert_eq!(
            verify_signed_url(&cfg, "/downloads/file.zip", Some(&q), "203.0.113.5", 1031),
            Err("signed_resource")
        );
        // Wrong IP fails.
        assert_eq!(
            verify_signed_url(&cfg, "/downloads/file.zip", Some(&q), "203.0.113.6", 1000),
            Err("signed_resource")
        );
        // Duplicate param fails.
        let dup = format!("expires=1000&expires=1000&sign={sig}");
        assert_eq!(
            verify_signed_url(&cfg, "/downloads/file.zip", Some(&dup), "203.0.113.5", 1000),
            Err("signed_resource")
        );
        for duplicate in ["%73ign=other", "%65xpires=1000", "%73ign"] {
            let query = format!("{q}&{duplicate}");
            assert!(verify_signed_url(
                &cfg,
                "/downloads/file.zip",
                Some(&query),
                "203.0.113.5",
                1000
            )
            .is_err());
        }
        // Bad signature fails.
        assert_eq!(
            verify_signed_url(
                &cfg,
                "/downloads/file.zip",
                Some("expires=1000&sign=00"),
                "203.0.113.5",
                1000
            ),
            Err("signed_resource")
        );
        // Missing `=` on sign/expires param fails closed.
        assert_eq!(
            verify_signed_url(
                &cfg,
                "/downloads/file.zip",
                Some(&format!("sign&expires=1000&sign={sig}")),
                "203.0.113.5",
                1000
            ),
            Err("signed_resource")
        );
        // Traversal path fails even with matching signature.
        let trav_sig = sign(secret, "/downloads/../secret", 1000, Some("203.0.113.5"));
        let trav_q = format!("expires=1000&sign={trav_sig}");
        assert_eq!(
            verify_signed_url(
                &cfg,
                "/downloads/../secret",
                Some(&trav_q),
                "203.0.113.5",
                1000
            ),
            Err("signed_resource")
        );
    }
}
