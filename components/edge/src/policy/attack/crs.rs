use super::{
    CompiledRuleEntry, Level, Levels, RuleMatch, RuleOverride, RuleOverrides, CATEGORIES,
    RETIRED_RULE_IDS,
};
use anyhow::{bail, ensure, Context, Result};
use include_dir::{include_dir, Dir};
use serde::Serialize;
use std::{collections::HashMap, fs};
use zentinel_modsec::{
    parser::{
        Action, DataAction, Directive, MetadataAction, OperatorName, Parser, RuleIdSelector,
        SecRule,
    },
    CompiledRuleset,
};

static CRS_RULES: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/vendor/owasp-crs/rules");
static UNICODE_MAPPING: &[u8] = include_bytes!("../../../vendor/owasp-crs/unicode.mapping");

// Explicit presets keep new CRS signatures from starting to block after a catalog update.
// Essential uses specific protocol violations and high-confidence attack signatures
// (including real libinjection in v0.17.0). Balanced adds broader PL1 heuristics while
// leaving prose/keyword/substring noise rules and PL2-PL4 rules to Strict.
const ESSENTIAL_RULES: &[u64] = &[
    // malformed_http
    920160, 920170, 920171, 920181, 920270, 921110, 921250,
    // malicious_upload
    920120, 922100, 922110, 932180, 933110, 944140,
    // crlf_injection
    921120, 921140, 921160, 921190,
    // generic_injection
    921200, 934100, 934130, 934150,
    // path_traversal
    930100, 930110,
    // file_inclusion
    930120, 930130, 930140, 931100, 931110,
    // command_injection
    932130, 932170, 932171, 932235, 932250, 932260, 932370, 932380,
    // php_injection & php_deserialization
    933100, 933140, 933160, 933170, 933200,
    // ssrf & template_injection
    934110, 934200,
    // xss
    941100, 941110, 941140,
    // sql_injection
    942100, 942170, 942270, 942280, 942540,
    // java_injection & java_deserialization
    944100, 944110, 944120, 944150,
];

const ADDITIONAL_BALANCED_RULES: &[u64] = &[
    // malformed_http
    920100, 920180, 920190, 920210, 920250, 920260, 920470, 920530, 920540, 920610, 920620,
    920660, 921240, 921421,
    // malicious_upload
    922120, 922130, 933220,
    // generic_injection
    934160,
    // file_inclusion
    931120,
    // command_injection
    932125, 932140, 932175, 932230, 932270, 932280, 932330,
    // php_injection
    933120, 933130, 933135, 933180, 933210,
    // ssrf
    934170, 934190,
    // xss
    941120, 941130, 941170, 941310, 941350, 941360,
    // sql_injection
    942140, 942160, 942190, 942240, 942290, 942320, 942350, 942500, 942550, 942560,
    // java_injection & java_deserialization
    944130, 944200, 944210,
];

const SETUP: &str = r#"
SecRuleEngine DetectionOnly
SecRequestBodyAccess On
SecUnicodeMapFile unicode.mapping 20127
SecAction "phase:1,pass,nolog,setvar:tx.crs_setup_version=4300,setvar:tx.detection_paranoia_level=4"
"#;

#[derive(Serialize)]
pub(super) struct Catalog {
    crs_version: &'static str,
    rules: Vec<RuleInfo>,
}

#[derive(Serialize)]
struct RuleInfo {
    id: u32,
    category: &'static str,
    message: String,
    paranoia: u8,
    essential: bool,
    balanced: bool,
    severity: &'static str,
    score: u16,
}

pub(super) struct Rules {
    directives: Vec<Directive>,
    _data_dir: tempfile::TempDir,
}

impl Rules {
    pub(super) fn load() -> Result<Self> {
        let data_dir = tempfile::tempdir().context("create OWASP CRS data directory")?;
        fs::write(data_dir.path().join("unicode.mapping"), UNICODE_MAPPING)
            .context("extract unicode.mapping")?;
        let mut configs = Vec::new();
        for file in CRS_RULES.files() {
            match file
                .path()
                .extension()
                .and_then(|extension| extension.to_str())
            {
                Some("data") => fs::write(data_dir.path().join(file.path()), file.contents())
                    .with_context(|| format!("extract CRS data {}", file.path().display()))?,
                Some("conf") => configs.push(file),
                _ => {}
            }
        }
        configs.sort_unstable_by_key(|file| file.path());
        let mut parser = Parser::new();
        parser.parse_with_location(SETUP, Some(&data_dir.path().join("setup.conf")))?;
        for file in configs {
            let path = data_dir.path().join(file.path());
            let source = file.contents_utf8().context("CRS file must be UTF-8")?;
            parser.parse_with_location(source, Some(&path))?;
        }
        let directives = parser.into_directives();
        for directive in &directives {
            if let Directive::SecRule(rule) = directive {
                if matches!(
                    rule.operator.name,
                    OperatorName::PmFromFile | OperatorName::IpMatchFromFile
                ) {
                    let path = std::path::Path::new(&rule.operator.argument);
                    ensure!(
                        path.starts_with(data_dir.path())
                            && path.is_file()
                            && !rule.operator.argument.contains("%{"),
                        "invalid embedded CRS data reference at {}",
                        rule.location
                    );
                }
            }
        }
        Ok(Self {
            directives,
            _data_dir: data_dir,
        })
    }

    pub(super) fn catalog(&self) -> Result<Catalog> {
        let mut rules = Vec::new();
        for directive in &self.directives {
            if let Directive::SecRule(rule) = directive {
                rules.extend(rule_info(rule)?);
            }
        }
        rules.sort_unstable_by_key(|rule| rule.id);
        Ok(Catalog {
            crs_version: "4.30.0",
            rules,
        })
    }

    pub(super) fn compile(
        &self,
        levels: Levels,
        rule_overrides: &RuleOverrides,
    ) -> Result<(CompiledRuleset, HashMap<String, CompiledRuleEntry>)> {
        let mut directives = self.directives.clone();
        let mut removals = Vec::new();
        let mut matches = HashMap::new();
        let mut unmatched_overrides = rule_overrides.clone();
        unmatched_overrides.retain(|id, _| !RETIRED_RULE_IDS.contains(id));
        let mut chain_observe: Option<bool> = None;
        for directive in &mut directives {
            let Directive::SecRule(rule) = directive else {
                chain_observe = None;
                continue;
            };
            let is_chained = rule.is_chained();
            if let Some(observe) = chain_observe {
                if observe {
                    strip_inbound_anomaly_score(rule);
                }
                if !is_chained {
                    chain_observe = None;
                }
                continue;
            }
            let Some(id) = rule.id() else {
                if is_chained {
                    chain_observe = Some(false);
                }
                continue;
            };
            let Some(info) = rule_info(rule)? else {
                if paranoia_level(rule)?.is_some() {
                    removals.push(RuleIdSelector::Single(id));
                }
                if is_chained {
                    chain_observe = Some(false);
                }
                continue;
            };
            let level = match unmatched_overrides.remove(&info.id) {
                Some(RuleOverride::Off) => None,
                Some(RuleOverride::Enabled) => Some("enabled"),
                Some(RuleOverride::Observe) => Some("observe"),
                None => match levels[CATEGORIES
                    .iter()
                    .position(|name| *name == info.category)
                    .unwrap()]
                {
                    Level::Off => None,
                    Level::Essential if !info.essential => None,
                    Level::Essential => Some("essential"),
                    Level::Balanced if !info.balanced => None,
                    Level::Balanced => Some("balanced"),
                    Level::Strict => Some("strict"),
                    Level::Observe => Some("observe"),
                },
            };
            let Some(level) = level else {
                removals.push(RuleIdSelector::Single(id));
                if is_chained {
                    chain_observe = Some(false);
                }
                continue;
            };
            let observe = level == "observe";
            if observe {
                strip_inbound_anomaly_score(rule);
            }
            if is_chained {
                chain_observe = Some(observe);
            }
            let previous = matches.insert(
                id.to_string(),
                CompiledRuleEntry {
                    rule: RuleMatch {
                        id: info.id,
                        category: info.category.into(),
                        message: info.message,
                        level: level.into(),
                    },
                    score: info.score,
                },
            );
            ensure!(previous.is_none(), "duplicate attack rule ID {id}");
        }
        ensure!(
            unmatched_overrides.is_empty(),
            "unknown attack protection rule IDs: {:?}",
            unmatched_overrides.keys().collect::<Vec<_>>()
        );
        // Prune PL0 helper rules when none of their consumer rules are active.
        if !matches.contains_key("920540") {
            removals.push(RuleIdSelector::Single(920539));
        }
        if !matches.contains_key("921180") {
            removals.push(RuleIdSelector::Single(921170));
        }
        if !matches.contains_key("922100") {
            removals.push(RuleIdSelector::Single(922160));
        }
        if !matches.contains_key("922110") {
            removals.push(RuleIdSelector::Single(922140));
            removals.push(RuleIdSelector::Single(922150));
        }
        if !matches.keys().any(|id| id.starts_with("941")) {
            removals.push(RuleIdSelector::Single(941010));
        }
        directives.push(Directive::SecRuleRemoveById(removals));
        let ruleset = CompiledRuleset::compile(directives).context("compile embedded OWASP CRS")?;
        Ok((ruleset, matches))
    }
}

fn strip_inbound_anomaly_score(rule: &mut SecRule) {
    // Observe-mode rules must remain purely informational and never contribute to
    // the CRS anomaly threshold across the starter rule or any chained continuations.
    rule.actions.retain(|action| {
        !matches!(
            action,
            Action::Data(DataAction::SetVar(spec))
                if spec.collection.eq_ignore_ascii_case("tx")
                    && spec
                        .key
                        .to_ascii_lowercase()
                        .starts_with("inbound_anomaly_score_pl")
        )
    });
}

fn rule_info(rule: &SecRule) -> Result<Option<RuleInfo>> {
    let Some(id) = rule.id() else { return Ok(None) };
    let Some(category) = category(rule, id) else {
        return Ok(None);
    };
    let paranoia =
        paranoia_level(rule)?.with_context(|| format!("CRS rule {id} has no paranoia level"))?;
    let (severity, score) = severity(rule)?;
    let essential = ESSENTIAL_RULES.contains(&id);
    let message = rule
        .actions
        .iter()
        .find_map(|action| match action {
            Action::Metadata(MetadataAction::Msg(message)) => Some(message.clone()),
            _ => None,
        })
        .with_context(|| format!("attack rule {id} has no message"))?;
    Ok(Some(RuleInfo {
        id: u32::try_from(id)?,
        category,
        message,
        paranoia,
        essential,
        balanced: essential || ADDITIONAL_BALANCED_RULES.contains(&id),
        severity,
        score,
    }))
}

fn severity(rule: &SecRule) -> Result<(&'static str, u16)> {
    let level = rule
        .actions
        .iter()
        .find_map(|action| match action {
            Action::Metadata(MetadataAction::Severity(severity)) => Some(*severity),
            _ => None,
        })
        .with_context(|| format!("attack rule {} has no severity", rule.location))?;
    Ok(match level {
        0..=2 => ("critical", 5),
        3 => ("error", 4),
        4 => ("warning", 3),
        5 => ("notice", 2),
        other => bail!("unsupported CRS severity {other} at {}", rule.location),
    })
}

fn tags(rule: &SecRule) -> impl Iterator<Item = &str> {
    rule.actions.iter().filter_map(|action| match action {
        Action::Metadata(MetadataAction::Tag(tag)) => Some(tag.as_str()),
        _ => None,
    })
}

fn category(rule: &SecRule, id: u64) -> Option<&'static str> {
    Some(match id {
        920100
        | 920160..=920190
        | 920200..=920202
        | 920210
        | 920230..=920271
        | 920275
        | 920280
        | 920290
        | 920460
        | 920470
        | 920510
        | 920521
        | 920530
        | 920540
        | 920610
        | 920620
        | 920660
        | 921110
        | 921180
        | 921210
        | 921220
        | 921240
        | 921250
        | 921421
        | 921422 => "malformed_http",
        921120 | 921130 | 921140 | 921150 | 921151 | 921160 | 921190 => "crlf_injection",
        920120 | 920121 | 922100 | 922110 | 922120 | 922130 | 932180 | 933110 | 933111 | 933220
        | 944140 => "malicious_upload",
        930100 | 930110 => "path_traversal",
        930120..=930999 | 931100..=931999 => "file_inclusion",
        932100..=932999 => "command_injection",
        933170 => "php_deserialization",
        933100..=933999 => "php_injection",
        934100..=934999 if tags(rule).any(|tag| tag == "attack-ssrf") => "ssrf",
        934100..=934999 if tags(rule).any(|tag| tag == "attack-ssti") => "template_injection",
        921200 | 934100..=934999 => "generic_injection",
        941100..=941999 => "xss",
        942100..=942999 => "sql_injection",
        944120 | 944200 | 944210 | 944240 => "java_deserialization",
        944100..=944999 => "java_injection",
        _ => return None,
    })
}

fn paranoia_level(rule: &SecRule) -> Result<Option<u8>> {
    let Some(tag) = tags(rule).find_map(|tag| tag.strip_prefix("paranoia-level/")) else {
        return Ok(None);
    };
    let paranoia = tag.parse::<u8>()?;
    ensure!(
        (1..=4).contains(&paranoia),
        "invalid CRS paranoia level at {}",
        rule.location
    );
    Ok(Some(paranoia))
}
