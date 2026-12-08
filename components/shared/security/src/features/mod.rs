//! Request-feature primitives (IP/CIDR normalization, safe path checking, User-Agent matching).

pub mod ip;
pub mod path;
pub mod ua;

pub use ip::{ip_in_cidr, normalize_ip, parse_normalized_ip, CompiledIpSet, IpCidr};
pub use path::is_safe_whitelist_path;
pub use ua::{classify_browser, classify_os, is_bot_ua, CompiledUaCheck, UaCheckConfig};
