mod access_log;
pub(crate) mod detail;
mod host;
pub(crate) mod runtime_logs;

pub(crate) use access_log::{
    AccessLogBuffer, AccessLogSpool, NodeAccessLog, RequestFailure, SiteMatch,
};
pub(crate) use host::{tcp_sockets, HealthEvent, HostCollector, HostTelemetry};

pub(crate) fn new_log_id() -> String {
    format!("{:032x}", rand::random::<std::num::NonZeroU128>())
}
