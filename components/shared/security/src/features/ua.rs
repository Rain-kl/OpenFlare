//! User-Agent classification and RE2 pattern matching.

use regex::RegexSet;
use serde::Deserialize;

/// Configuration for User-Agent presence, bot/abnormal blocks, custom patterns, and allowlists.
#[derive(Debug, Clone, Deserialize, Default)]
pub struct UaCheckConfig {
    #[serde(default)]
    pub require_ua: bool,
    #[serde(default)]
    pub browsers: Vec<String>,
    #[serde(default)]
    pub operating_systems: Vec<String>,
    #[serde(default)]
    pub match_mode: String,
    #[serde(default)]
    pub block_common_bots: bool,
    #[serde(default)]
    pub block_abnormal_ua: bool,
    #[serde(default)]
    pub block_custom_ua: bool,
    #[serde(default)]
    pub custom_ua_patterns: Vec<String>,
}

/// Precompiled User-Agent policy matcher.
#[derive(Debug, Clone)]
pub struct CompiledUaCheck {
    config: UaCheckConfig,
    custom_patterns: Option<RegexSet>,
}

impl CompiledUaCheck {
    pub fn compile(config: UaCheckConfig) -> Result<Self, regex::Error> {
        let custom_patterns = (!config.custom_ua_patterns.is_empty())
            .then(|| RegexSet::new(&config.custom_ua_patterns))
            .transpose()?;
        Ok(Self {
            config,
            custom_patterns,
        })
    }

    /// Evaluates whether `user_agent` passes this check (`true` = allowed, `false` = blocked branch).
    pub fn matches(&self, user_agent: &str) -> bool {
        let config = &self.config;
        let ua = user_agent.trim();
        if config.require_ua && ua.is_empty() {
            return false;
        }
        let browser = classify_browser(ua);
        let os = classify_os(ua);
        if config.block_common_bots && (browser == "Bot" || os == "Bot") {
            return false;
        }
        if config.block_abnormal_ua && (browser == "Other" || browser == "Unknown") {
            return false;
        }
        if config.block_custom_ua
            && self
                .custom_patterns
                .as_ref()
                .is_some_and(|patterns| patterns.is_match(ua))
        {
            return false;
        }
        let browser_ok = config.browsers.iter().any(|v| v == browser);
        let os_ok = config.operating_systems.iter().any(|v| v == os);
        if config.browsers.is_empty() && config.operating_systems.is_empty() {
            return true;
        }
        if config.browsers.is_empty() {
            return os_ok;
        }
        if config.operating_systems.is_empty() {
            return browser_ok;
        }
        if config.match_mode == "and" {
            browser_ok && os_ok
        } else {
            browser_ok || os_ok
        }
    }
}

/// Detects common crawler/bot keywords prior to browser/OS spoofing checks.
pub fn is_bot_ua(ua_lower: &str) -> bool {
    ua_lower.contains("bot")
        || ua_lower.contains("spider")
        || ua_lower.contains("crawler")
        || ua_lower.contains("slurp")
}

/// Classifies a User-Agent string into a normalized browser family.
pub fn classify_browser(ua: &str) -> &'static str {
    let ua = ua.to_ascii_lowercase();
    if is_bot_ua(&ua) {
        "Bot"
    } else if ua.contains("micromessenger") {
        "WeChat"
    } else if ua.contains("postman") {
        "Postman"
    } else if ua.contains("curl/") || ua.contains("wget/") {
        "CLI"
    } else if ua.contains("edg/") || ua.contains("edgios/") || ua.contains("edga/") {
        "Edge"
    } else if ua.contains("opr/") || ua.contains("opera") {
        "Opera"
    } else if ua.contains("firefox") || ua.contains("fxios") {
        "Firefox"
    } else if (ua.contains("crios") || ua.contains("chrome")) && !ua.contains("chromium") {
        "Chrome"
    } else if ua.contains("chromium") {
        "Chromium"
    } else if ua.contains("safari") {
        "Safari"
    } else if ua.is_empty() {
        "Unknown"
    } else {
        "Other"
    }
}

/// Classifies a User-Agent string into a normalized operating system family.
pub fn classify_os(ua: &str) -> &'static str {
    let ua = ua.to_ascii_lowercase();
    if is_bot_ua(&ua) {
        "Bot"
    } else if ua.contains("android") {
        "Android"
    } else if ua.contains("iphone")
        || ua.contains("ipad")
        || ua.contains("ipod")
        || ua.contains("ios")
    {
        "iOS"
    } else if ua.contains("windows") {
        "Windows"
    } else if ua.contains("mac os x") || ua.contains("macintosh") || ua.contains("macos") {
        "macOS"
    } else if ua.contains("cros") {
        "Chrome OS"
    } else if ua.contains("linux") {
        "Linux"
    } else {
        "Other"
    }
}
