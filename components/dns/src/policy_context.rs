use crate::geo::ClientProfile;
use crate::protocol::SnapshotNode;
use anyhow::{Context, Result};
use chrono::{DateTime, Timelike, Utc};
use chrono_tz::Tz;
use serde::Deserialize;
use serde_json::{Map, Value, json};
use std::net::IpAddr;

#[derive(Clone, Default, Deserialize)]
pub struct PolicyContext {
    #[serde(default)]
    pub precise_client: bool,
    #[serde(default)]
    pub ipv4_scope: u8,
    #[serde(default)]
    pub ipv6_scope: u8,
    #[serde(default)]
    pub time_zones: Vec<String>,
    #[serde(default)]
    strings: Vec<String>,
    #[serde(default)]
    pools: Vec<Value>,
}

impl PolicyContext {
    pub fn has_cname(&self) -> bool {
        self.pools.iter().any(|p| p.get("cname").is_some())
    }

    pub fn request(
        &self,
        client: &ClientProfile,
        domain: &str,
        qtype: &str,
        unix_secs: u64,
    ) -> Result<Value> {
        let mut clock = Map::new();
        if !self.time_zones.is_empty() {
            let now = DateTime::<Utc>::from_timestamp(unix_secs.try_into()?, 0)
                .context("invalid SmartDNS request time")?;
            for (index, zone) in self.time_zones.iter().enumerate() {
                let local = now.with_timezone(&zone.parse::<Tz>()?);
                clock.insert(
                    format!("t{index}"),
                    json!(local.hour() * 60 + local.minute()),
                );
            }
        }
        let arguments: Map<String, Value> = self
            .strings
            .iter()
            .enumerate()
            .map(|(index, value)| (format!("s{index}"), json!(value)))
            .collect();
        let pools: Map<String, Value> = self
            .pools
            .iter()
            .enumerate()
            .map(|(index, value)| (format!("r{index}"), value.clone()))
            .collect();
        Ok(json!({
            "client": {
                "country": client.country_iso.to_ascii_uppercase(),
                "region": client.region_code.to_ascii_uppercase(),
                "continent": client.continent_code.to_ascii_uppercase(),
                "asn": client.asn,
                "asn_name": client.asn_name,
                "asn_name_folded": client.asn_name.to_lowercase(),
                "ip_family": client.ip_family,
                "ip_bits": if self.precise_client { address_bits(client) } else { String::new() },
            },
            "domain": domain,
            "qtype": qtype,
            "clock": clock,
            "arguments": arguments,
            "pools": pools,
        }))
    }
}

fn address_bits(client: &ClientProfile) -> String {
    let Ok(ip) = client.client_ip.parse::<IpAddr>() else {
        return String::new();
    };
    let (family, bytes) = match ip.to_canonical() {
        IpAddr::V4(addr) => ('4', addr.octets().to_vec()),
        IpAddr::V6(addr) => ('6', addr.octets().to_vec()),
    };
    let bit_len = bytes.len() * 8;
    let known = client
        .ecs_source_bits
        .map(usize::from)
        .unwrap_or(bit_len)
        .min(bit_len);
    let mut result = String::with_capacity(known + 1);
    result.push(family);
    for index in 0..known {
        result.push(if bytes[index / 8] & (1 << (7 - index % 8)) == 0 {
            '0'
        } else {
            '1'
        });
    }
    result
}

#[derive(Debug, Deserialize)]
pub struct BranchRouting {
    pub cname: Option<String>,
    pub primary: PoolFilters,
    pub backup: Option<BackupPool>,
    #[serde(default)]
    pub no_data: bool,
}

#[derive(Debug, Deserialize)]
pub struct BackupPool {
    pub filters: PoolFilters,
    pub max_answers: Option<usize>,
    pub ttl: Option<u32>,
    #[serde(default)]
    pub overflow: bool,
}

#[derive(Debug, Deserialize)]
pub struct PoolFilters {
    node_ids: Option<Vec<String>>,
    countries: Option<Vec<String>>,
    tags: Option<Vec<String>>,
    exclude: Option<PoolFiltersExclusions>,
}

#[derive(Debug, Deserialize)]
struct PoolFiltersExclusions {
    node_ids: Option<Vec<String>>,
    countries: Option<Vec<String>>,
    tags: Option<Vec<String>>,
}

impl PoolFilters {
    pub fn matches(&self, node: &SnapshotNode) -> bool {
        let matches = |values: Option<&[String]>, value: &str| {
            values
                .unwrap_or_default()
                .iter()
                .any(|item| item.eq_ignore_ascii_case(value))
        };
        let tags_match =
            |tags: Option<&[String]>| node.tags.iter().any(|tag| matches(tags, &tag.slug));
        if let Some(exclude) = &self.exclude
            && (matches(exclude.node_ids.as_deref(), &node.node_id)
                || matches(exclude.countries.as_deref(), &node.country)
                || tags_match(exclude.tags.as_deref()))
        {
            return false;
        }
        (self.node_ids.as_deref().unwrap_or_default().is_empty()
            || matches(self.node_ids.as_deref(), &node.node_id))
            && (self.countries.as_deref().unwrap_or_default().is_empty()
                || matches(self.countries.as_deref(), &node.country))
            && (self.tags.as_deref().unwrap_or_default().is_empty()
                || tags_match(self.tags.as_deref()))
    }
}
