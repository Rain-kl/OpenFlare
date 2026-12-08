//! Normalized IP address and CIDR matching utilities.

use std::collections::HashSet;
use std::net::IpAddr;

/// Converts IPv4-mapped IPv6 addresses (`::ffff:a.b.c.d`) into canonical IPv4 addresses.
pub fn normalize_ip(ip: IpAddr) -> IpAddr {
    match ip {
        IpAddr::V6(v6) => v6.to_ipv4_mapped().map_or(IpAddr::V6(v6), IpAddr::V4),
        IpAddr::V4(v4) => IpAddr::V4(v4),
    }
}

/// Parses and normalizes an IP address string.
pub fn parse_normalized_ip(raw: &str) -> Option<IpAddr> {
    raw.trim().parse::<IpAddr>().ok().map(normalize_ip)
}

/// Pre-parsed CIDR matcher supporting both IPv4, IPv6, and IPv4-mapped IPv6 prefixes.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum IpCidr {
    V4 { network: u32, mask: u32 },
    V6 { network: u128, mask: u128 },
}

impl IpCidr {
    pub fn parse(raw: &str) -> Option<Self> {
        let (network, prefix) = raw.trim().split_once('/')?;
        let addr = network.trim().parse::<IpAddr>().ok()?;
        let prefix = prefix.trim().parse::<u32>().ok()?;
        match addr {
            IpAddr::V4(v4) => (prefix <= 32).then(|| {
                let mask = if prefix == 0 {
                    0
                } else {
                    u32::MAX << (32 - prefix)
                };
                Self::V4 {
                    network: u32::from(v4) & mask,
                    mask,
                }
            }),
            IpAddr::V6(v6) => {
                if let Some(mapped) = v6.to_ipv4_mapped() {
                    if (96..=128).contains(&prefix) {
                        let v4_prefix = prefix - 96;
                        let mask = if v4_prefix == 0 {
                            0
                        } else {
                            u32::MAX << (32 - v4_prefix)
                        };
                        return Some(Self::V4 {
                            network: u32::from(mapped) & mask,
                            mask,
                        });
                    }
                }
                (prefix <= 128).then(|| {
                    let mask = if prefix == 0 {
                        0
                    } else {
                        u128::MAX << (128 - prefix)
                    };
                    Self::V6 {
                        network: u128::from(v6) & mask,
                        mask,
                    }
                })
            }
        }
    }

    pub fn contains(self, ip: IpAddr) -> bool {
        match (self, normalize_ip(ip)) {
            (Self::V4 { network, mask }, IpAddr::V4(v4)) => (u32::from(v4) & mask) == network,
            (Self::V6 { network, mask }, IpAddr::V6(v6)) => (u128::from(v6) & mask) == network,
            _ => false,
        }
    }
}

/// Checks whether a string IP address belongs to a string CIDR block.
pub fn ip_in_cidr(ip: &str, cidr: &str) -> bool {
    let Some(ip) = parse_normalized_ip(ip) else {
        return false;
    };
    IpCidr::parse(cidr).is_some_and(|parsed| parsed.contains(ip))
}

/// Precompiled IP and CIDR membership matcher for hot-path lookups.
#[derive(Debug, Clone, Default)]
pub struct CompiledIpSet {
    exact: HashSet<IpAddr>,
    cidrs: Vec<IpCidr>,
}

impl CompiledIpSet {
    pub fn from_entries<'a>(entries: impl IntoIterator<Item = &'a str>) -> Self {
        let mut set = Self::default();
        for entry in entries {
            if entry.contains('/') {
                if let Some(cidr) = IpCidr::parse(entry) {
                    set.cidrs.push(cidr);
                }
            } else if let Some(ip) = parse_normalized_ip(entry) {
                set.exact.insert(ip);
            }
        }
        set
    }

    pub fn contains(&self, ip: IpAddr) -> bool {
        let ip = normalize_ip(ip);
        self.exact.contains(&ip) || self.cidrs.iter().any(|cidr| cidr.contains(ip))
    }
}
