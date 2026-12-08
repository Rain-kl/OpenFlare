//! Vendored OWASP CRS 4.30 rule loader and selective rule compilation for `ZentinelEngine`.

use crate::engine::{EngineRuleCatalog, EngineRuleMetadata};
use crate::error::SecurityError;
use anyhow::{bail, ensure, Context, Result};
use include_dir::{include_dir, Dir};
use std::collections::{BTreeSet, HashSet};
use std::fs;
use zentinel_modsec::{
    parser::{Action, Directive, MetadataAction, OperatorName, Parser, RuleIdSelector, SecRule},
    CompiledRuleset,
};

static CRS_RULES: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/vendor/owasp-crs/rules");
static UNICODE_MAPPING: &[u8] = include_bytes!("../../../vendor/owasp-crs/unicode.mapping");

pub(crate) const CRS_VERSION: &str = "4.30.0";

// Explicit presets keep newly added upstream CRS signatures from silently changing default presets.
pub(crate) const ESSENTIAL_RULES: &[u64] = &[
    // malformed_http
    920160, 920170, 920171, 920181, 920270, 921110, 921250, // malicious_upload
    920120, 922100, 922110, 932180, 933110, 944140, // xxe & csrf
    11071, 11151, // crlf_injection
    921120, 921140, 921160, 921190, // generic_injection
    921200, 934100, 934130, 934150, // path_traversal
    930100, 930110, // file_inclusion
    930120, 930130, 930140, 931100, 931110, // command_injection
    932130, 932170, 932171, 932235, 932250, 932260, 932370, 932380,
    // php_injection & php_deserialization
    933100, 933140, 933160, 933170, 933200, // ssrf & template_injection
    934110, 934200, // xss
    941100, 941110, 941140, // sql_injection
    942100, 942170, 942270, 942280, 942540, // java_injection & java_deserialization
    944100, 944110, 944120, 944150,
];

pub(crate) const ADDITIONAL_BALANCED_RULES: &[u64] = &[
    // malformed_http
    920100, 920180, 920190, 920210, 920250, 920260, 920470, 920530, 920540, 920610, 920620, 920660,
    921240, 921421, // malicious_upload
    922120, 922130, 933220, // generic_injection
    934160, // file_inclusion
    931120, // command_injection
    932125, 932140, 932175, 932230, 932236, 932270, 932280, 932330, // php_injection
    933120, 933130, 933135, 933180, 933210, // ssrf
    934170, 934190, // xss
    941120, 941130, 941170, 941310, 941350, 941360, // sql_injection
    942140, 942160, 942190, 942240, 942290, 942320, 942350, 942500, 942550, 942560,
    // java_injection & java_deserialization
    944130, 944200, 944210,
];

const SETUP: &str = r#"
SecRuleEngine DetectionOnly
SecRequestBodyAccess On
SecUnicodeMapFile unicode.mapping 20127
SecAction "phase:1,pass,nolog,setvar:tx.crs_setup_version=4300,setvar:tx.detection_paranoia_level=4"
SecRule REQUEST_HEADERS:Content-Type "@rx (?i)^\s*text/plain(?:;|\s|$)" "id:100001,phase:1,pass,nolog,ctl:ruleRemoveById=921150"
"#;

const SUPPLEMENTAL: &str = r#"
SecRule REQUEST_BODY|ARGS "@rx (?is)<!\s*entity\b|<!\s*doctype\b[^>]*\bsystem\b" "id:11071,phase:2,pass,nolog,severity:'CRITICAL',msg:'XML external entity or SYSTEM DTD declaration'"
SecRule REQUEST_BODY|ARGS "@rx (?is)<!\s*doctype\b[^>]*\bpublic\b" "id:11072,phase:2,pass,nolog,severity:'CRITICAL',msg:'Non-standard XML PUBLIC DTD declaration',chain"
SecRule MATCHED_VAR "!@rx (?is)<!\s*doctype\b[^>]*\bpublic\s+[\"']-\/\/(?:w3c|oasis|apple|wapforum|ietf|mathml)\/\/dtd\b"
SecRule TX:openflare_csrf_context "@streq cross_origin" "id:11151,phase:1,pass,nolog,severity:'CRITICAL',msg:'Cross-origin request with cookies and an unsafe method'"
SecRule TX:openflare_csrf_context "@streq missing_origin" "id:11152,phase:1,pass,nolog,severity:'CRITICAL',msg:'Request with cookies and an unsafe method has no verifiable origin'"
"#;

pub(crate) struct CrsRuleSource {
    directives: Vec<Directive>,
    _data_dir: tempfile::TempDir,
}

impl CrsRuleSource {
    pub(crate) fn load() -> Result<Self> {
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
        parser.parse(SUPPLEMENTAL)?;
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

    pub(crate) fn catalog(&self) -> Result<EngineRuleCatalog> {
        let mut rules = Vec::new();
        for directive in &self.directives {
            if let Directive::SecRule(rule) = directive {
                rules.extend(rule_info(rule)?);
            }
        }
        rules.sort_unstable_by_key(|rule| rule.id);
        Ok(EngineRuleCatalog {
            engine_id: "zentinel-modsec".into(),
            ruleset_version: CRS_VERSION.into(),
            rules,
        })
    }

    pub(crate) fn compile_rule_ids(
        &self,
        active_rule_ids: &BTreeSet<u32>,
    ) -> Result<CompiledRuleset, SecurityError> {
        if active_rule_ids.is_empty() {
            return Ok(CompiledRuleset::new());
        }
        let mut directives = self.directives.clone();
        let mut removals = Vec::new();
        let mut seen = HashSet::new();
        let mut unmatched = active_rule_ids.clone();

        for directive in &directives {
            let Directive::SecRule(rule) = directive else {
                continue;
            };
            let Some(id) = rule.id() else { continue };
            let info = rule_info(rule).map_err(|err| SecurityError::Engine {
                engine: "zentinel-modsec",
                message: err.to_string(),
            })?;
            let Some(info) = info else {
                let pl = paranoia_level(rule).map_err(|err| SecurityError::Engine {
                    engine: "zentinel-modsec",
                    message: err.to_string(),
                })?;
                if pl.is_some() {
                    removals.push(RuleIdSelector::Single(id));
                }
                continue;
            };
            if !unmatched.remove(&info.id) {
                removals.push(RuleIdSelector::Single(id));
                continue;
            }
            if !seen.insert(info.id) {
                return Err(SecurityError::DuplicateRuleId(info.id));
            }
        }

        if !unmatched.is_empty() {
            return Err(SecurityError::UnknownRuleIds(
                unmatched.into_iter().collect(),
            ));
        }

        // Prune PL0 helper rules when none of their consumer rules are active.
        if !seen.contains(&920540) {
            removals.push(RuleIdSelector::Single(920539));
        }
        if !seen.contains(&921180) {
            removals.push(RuleIdSelector::Single(921170));
        }
        if !seen.contains(&922100) {
            removals.push(RuleIdSelector::Single(922160));
        }
        if !seen.contains(&922110) {
            removals.push(RuleIdSelector::Single(922140));
            removals.push(RuleIdSelector::Single(922150));
        }
        if !seen.iter().any(|id| (941000..=941999).contains(id)) {
            removals.push(RuleIdSelector::Single(941010));
        }

        directives.push(Directive::SecRuleRemoveById(removals));
        CompiledRuleset::compile(directives).map_err(|err| SecurityError::Engine {
            engine: "zentinel-modsec",
            message: format!("compile embedded OWASP CRS: {err}"),
        })
    }
}

fn rule_info(rule: &SecRule) -> Result<Option<EngineRuleMetadata>> {
    let Some(id) = rule.id() else {
        return Ok(None);
    };
    let Some(category) = category(rule, id) else {
        return Ok(None);
    };
    let paranoia = match id {
        11071 | 11072 | 11151 | 11152 => None,
        _ => Some(
            paranoia_level(rule)?
                .with_context(|| format!("CRS rule {id} has no paranoia level"))?,
        ),
    };
    let severity = severity(rule)?;
    let essential = ESSENTIAL_RULES.contains(&id);
    let message = rule
        .actions
        .iter()
        .find_map(|action| match action {
            Action::Metadata(MetadataAction::Msg(message)) => Some(message.clone()),
            _ => None,
        })
        .with_context(|| format!("attack rule {id} has no message"))?;
    Ok(Some(EngineRuleMetadata {
        id: u32::try_from(id)?,
        category: category.to_owned(),
        message,
        paranoia,
        essential,
        balanced: essential || ADDITIONAL_BALANCED_RULES.contains(&id),
        severity: severity.to_owned(),
    }))
}

fn severity(rule: &SecRule) -> Result<&'static str> {
    let level = rule
        .actions
        .iter()
        .find_map(|action| match action {
            Action::Metadata(MetadataAction::Severity(severity)) => Some(*severity),
            _ => None,
        })
        .with_context(|| format!("attack rule {} has no severity", rule.location))?;
    Ok(match level {
        0..=2 => "critical",
        3 => "error",
        4 => "warning",
        5 => "notice",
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
        11071 | 11072 => "xxe",
        11151 | 11152 => "csrf",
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
