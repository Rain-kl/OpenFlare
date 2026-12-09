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
    v4: Vec<(u32, u32)>,
    v6: Vec<(u128, u128)>,
}

impl CompiledIpSet {
    pub fn from_entries<'a>(entries: impl IntoIterator<Item = &'a str>) -> Self {
        let mut set = Self::default();
        for entry in entries {
            if entry.contains('/') {
                match IpCidr::parse(entry) {
                    Some(IpCidr::V4 { network, mask }) => set.v4.push((network, network | !mask)),
                    Some(IpCidr::V6 { network, mask }) => set.v6.push((network, network | !mask)),
                    None => {}
                }
            } else if let Some(ip) = parse_normalized_ip(entry) {
                set.exact.insert(ip);
            }
        }
        merge_overlaps(&mut set.v4);
        merge_overlaps(&mut set.v6);
        set
    }

    pub fn contains(&self, ip: IpAddr) -> bool {
        let ip = normalize_ip(ip);
        self.exact.contains(&ip)
            || match ip {
                IpAddr::V4(v4) => contains_addr(&self.v4, u32::from(v4)),
                IpAddr::V6(v6) => contains_addr(&self.v6, u128::from(v6)),
            }
    }
}

// Disjoint sorted ranges allow a single predecessor lookup even for nested prefixes.
fn merge_overlaps<T: Ord + Copy>(ranges: &mut Vec<(T, T)>) {
    ranges.sort_unstable();
    ranges.dedup_by(|next, previous| {
        if next.0 <= previous.1 {
            previous.1 = previous.1.max(next.1);
            true
        } else {
            false
        }
    });
}

fn contains_addr<T: Ord + Copy>(ranges: &[(T, T)], addr: T) -> bool {
    let pos = ranges.partition_point(|&(start, _)| start <= addr);
    pos != 0 && addr <= ranges[pos - 1].1
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn indexed_membership_agrees_with_linear_reference() {
        let entries = [
            "192.0.2.80/29",
            "192.0.2.82/32",
            "192.0.2.72/29",
            "192.0.2.81/28",
            "192.0.2.127",
            "::ffff:192.0.2.200/125",
            "2001:db8::44/124",
            "2001:db8::4e/127",
            "2001:db8::ff",
            "255.255.255.255/32",
            "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128",
            "not-a-prefix/24",
        ];
        let set = CompiledIpSet::from_entries(entries);
        let ips = (0..=255)
            .flat_map(|n| {
                [
                    format!("192.0.2.{n}"),
                    format!("::ffff:192.0.2.{n}"),
                    format!("2001:db8::{n:x}"),
                ]
            })
            .chain(
                [
                    "0.0.0.0",
                    "255.255.255.255",
                    "::",
                    "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff",
                ]
                .map(str::to_owned),
            );
        for raw in ips {
            let ip = raw.parse::<IpAddr>().unwrap();
            let expected = entries.iter().any(|entry| {
                parse_normalized_ip(entry) == Some(normalize_ip(ip))
                    || IpCidr::parse(entry).is_some_and(|cidr| cidr.contains(ip))
            });
            assert_eq!(set.contains(ip), expected, "{raw}");
        }
    }

    #[test]
    fn default_routes_only_match_their_normalized_family() {
        let v4 = CompiledIpSet::from_entries(["192.0.2.1/32", "0.0.0.0/0"]);
        let v6 = CompiledIpSet::from_entries(["2001:db8::1/128", "::/0"]);
        for raw in ["192.0.2.1", "::ffff:192.0.2.1", "2001:db8::1"] {
            let ip = raw.parse().unwrap();
            assert_eq!(v4.contains(ip), normalize_ip(ip).is_ipv4());
            assert_eq!(v6.contains(ip), normalize_ip(ip).is_ipv6());
        }
    }
}
