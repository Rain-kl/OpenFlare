import type { XYPosition } from '@xyflow/react';
import type { ComputeCapacity } from './compute/types';

export type ReleaseChannel = 'stable' | 'preview';

export type NodeType = 'edge_node' | 'compute_node';

export type NodeStatus = 'online' | 'offline' | 'pending' | 'quarantined';

export type EdgeStatus = 'healthy' | 'unhealthy' | 'unknown';

export type ApplyResult = 'success' | 'warning' | 'failed' | '';

export interface NodeItem {
  id: number;
  owner_user_id?: string;
  node_id: string;
  node_type: NodeType;
  name: string;
  ip: string;
  ip_manual_override: boolean;
  ipv4?: string;
  ipv6?: string;
  ipv4_override?: string;
  ipv6_override?: string;
  asn?: number;
  asn_org?: string;
  ofc_peer_listen_port?: number;
  tunnel_ingress_port?: number;
  tunnel_ingress_live_port?: number;
  capacity_bandwidth_mbps?: number;
  capacity_connections?: number;
  capacity_weight?: number;
  tags?: NodeTagSummary[];
  geo_name: string;
  geo_source?: string;
  geo_latitude?: number | null;
  geo_longitude?: number | null;
  geo_manual_override: boolean;
  access_token: string;
  auto_update_enabled: boolean;
  edge_update_supported?: boolean;
  update_requested: boolean;
  update_channel: ReleaseChannel;
  update_tag: string;
  restart_edge_requested: boolean;
  version: string;
  ext_version: string;
  edge_status: EdgeStatus;
  edge_message: string;
  status: NodeStatus;
  quarantined_at?: string | null;
  quarantine_reason?: string;
  current_version: string;
  last_seen_at: string;
  last_error: string;
  latest_apply_result: ApplyResult;
  latest_apply_message: string;
  latest_apply_checksum: string;
  latest_main_config_checksum: string;
  latest_route_config_checksum: string;
  latest_support_file_count: number;
  latest_apply_at?: string | null;
  created_at: string;
  updated_at: string;
  monitoring?: NodeMonitoring;
  compute_invoke_socket?: string;
  host_fingerprint?: string;
  compute_capacity?: ComputeCapacity;
  compute_target_executor?: boolean;
  compute_capacity_at?: string;
}

export interface NodeMonitoring {
  system?: string;
  metric?: Pick<
    NodeMetricSnapshot,
    | 'captured_at'
    | 'cpu_usage_percent'
    | 'memory_used_bytes'
    | 'memory_total_bytes'
    | 'storage_used_bytes'
    | 'storage_total_bytes'
    | 'net_in'
    | 'net_out'
  >;
  ping?: NodeMonitoringPing[];
}

export interface NodeMonitoringPing {
  task_id: number;
  name: string;
  samples: Pick<PingRecord, 'recorded_at' | 'value'>[];
}

export interface NodeCertificateDelivery {
  certificate_id: number;
  certificate_name: string;
  primary_domain: string;
  provider: string;
  apply_status: string;
  not_after?: string | null;
  cert_sha256: string;
  current_cert_sha256: string;
  matches_current: boolean;
  release_sequence: number;
  delivery_count: number;
  first_delivered_at: string;
  last_delivered_at: string;
}

export interface NodeQuarantineInput {
  reason: string;
  rotate_acme_certs: boolean;
}

export interface NodeQuarantineResult {
  node: NodeItem;
  exposed_certificates: NodeCertificateDelivery[];
  rotated_certificate_ids: number[];
  rotation_errors: Record<number, string>;
  manual_action_certificate_ids: number[];
  dns_switched_groups: string[];
  dns_unbacked_groups: string[];
}

export interface NodeListQuery {
  page?: number;
  page_size?: number;
  search?: string;
  status?: NodeStatus | '';
  node_type?: NodeType | '';
  include_monitoring?: boolean;
}

export interface NodeListResult {
  total: number;
  results: NodeItem[];
  page: number;
  page_size: number;
  monitoring_unavailable?: boolean;
}

export interface NodeBootstrapToken {
  discovery_token: string;
}

export interface NodeMutationPayload {
  node_type: NodeType;
  name: string;
  ip: string;
  ip_manual_override: boolean;
  ipv4_override?: string;
  ipv6_override?: string;
  auto_update_enabled: boolean;
  ofc_peer_listen_port?: number;
  capacity_bandwidth_mbps?: number;
  capacity_connections?: number;
  capacity_weight?: number;
  tags?: NodeTagBindingInput[];
  geo_name: string;
  geo_latitude?: number | null;
  geo_longitude?: number | null;
  geo_manual_override: boolean;
}

export interface NodeAgentReleaseInfo {
  tag_name: string;
  body: string;
  html_url: string;
  published_at: string;
  current_version: string;
  has_update: boolean;
  channel: ReleaseChannel;
  prerelease: boolean;
  update_requested: boolean;
  requested_channel: ReleaseChannel;
  requested_tag: string;
}

export interface NodeAgentUpdatePayload {
  channel?: ReleaseChannel;
  tag_name?: string;
}

export interface NodeSystemProfile {
  hostname: string;
  os_name: string;
  os_version: string;
  kernel_version: string;
  architecture: string;
  cpu_model: string;
  cpu_cores: number;
  cpu_physical_cores?: number;
  virtualization?: string;
  gpu_name?: string;
  total_memory_bytes: number;
  swap_total_bytes?: number;
  total_disk_bytes: number;
  ipv4?: string;
  ipv6?: string;
  probe_version?: string;
  uptime_seconds: number;
  reported_at: string;
}

export interface NodeMetricSnapshot {
  captured_at: string;
  cpu_usage_percent: number;
  gpu_usage_percent?: number;
  memory_used_bytes: number;
  memory_total_bytes: number;
  swap_used_bytes?: number;
  swap_total_bytes?: number;
  load1?: number;
  load5?: number;
  load15?: number;
  temp?: number;
  storage_used_bytes: number;
  storage_total_bytes: number;
  disk_read_bytes: number;
  disk_write_bytes: number;
  net_in?: number;
  net_out?: number;
  net_total_up?: number;
  net_total_down?: number;
  process_count?: number;
  tcp_connections?: number;
  udp_connections?: number;
  uptime_seconds?: number;
  edge_connections: number;
}

export type PingTaskType = 'icmp' | 'tcp' | 'http';

export interface PingTask {
  id: number;
  weight: number;
  name: string;
  clients: string[];
  default_on: boolean;
  type: PingTaskType;
  target: string;
  interval: number;
  created_at: string;
  updated_at: string;
}

export interface PingTaskPayload {
  name: string;
  clients: string[];
  default_on: boolean;
  type: PingTaskType;
  target: string;
  interval: number;
}

export interface PingTaskBatchUpdateItem extends PingTaskPayload {
  id: number;
}

export interface PingTaskStats {
  id: number;
  name: string;
  type: PingTaskType;
  target: string;
  interval: number;
  min: number;
  max: number;
  avg: number;
  latest: number;
  p50: number;
  p99: number;
  p99_p50_ratio: number;
  loss: number;
  total: number;
}

export interface PingRecord {
  task_id: number;
  recorded_at: string;
  value: number;
}

export interface NodePingRecords {
  node_id: string;
  hours: number;
  tasks: PingTaskStats[];
  records: PingRecord[];
}

export interface ExecStatus {
  enabled: boolean;
  demo_mode: boolean;
}

export interface ExecTaskResult {
  id?: number;
  task_id: string;
  client: string;
  node_name: string;
  result: string;
  exit_code: number | null;
  finished_at: string | null;
  created_at: string;
}

export interface ExecTask {
  task_id: string;
  command: string;
  clients: string[];
  created_by: number;
  created_at: string;
  results: ExecTaskResult[];
}

export interface ExecRunPayload {
  command: string;
  clients: string[];
  timeout_seconds?: number;
}

export interface ExecRunResponse {
  task_id: string;
  command: string;
  clients: string[];
  online_clients: string[];
  offline_clients: string[];
  created_at: string;
  results: ExecTaskResult[];
}

export interface NodeHealthEvent {
  event_type: string;
  severity: string;
  status: string;
  message: string;
  metadata_json?: string;
  first_triggered_at: string;
  last_triggered_at: string;
  reported_at: string;
  resolved_at?: string | null;
}

export interface NodeTrafficSummary {
  window_started_at: string;
  window_ended_at: string;
  request_count: number;
  unique_visitor_count: number;
  error_count: number;
  estimated_qps: number;
  error_rate_percent: number;
}

export interface NodeHealthSummary {
  active_alerts: number;
  critical_alerts: number;
  warning_alerts: number;
  info_alerts: number;
  resolved_alerts: number;
  has_capacity_risk: boolean;
  has_traffic_risk: boolean;
  has_runtime_risk: boolean;
}

export interface NodeTrafficDistributions {
  status_codes: DistributionItem[];
  top_domains: DistributionItem[];
  source_countries: DistributionItem[];
}

export interface NodeObservabilityAnalytics {
  traffic: NodeTrafficSummary | null;
  distributions: NodeTrafficDistributions;
  health: NodeHealthSummary | null;
}

export interface NodeObservabilityTrends {
  traffic_24h: TrafficTrendPoint[];
  capacity_24h: CapacityTrendPoint[];
  network_24h: NetworkTrendPoint[];
  disk_io_24h: DiskIOTrendPoint[];
}

export interface NodeObservability {
  node_id: string;
  profile: NodeSystemProfile | null;
  metric_snapshots: NodeMetricSnapshot[];
  health_events: NodeHealthEvent[];
  analytics?: NodeObservabilityAnalytics;
  trends?: NodeObservabilityTrends;
}

export type NodeFleetRange = '1h' | '6h' | '24h' | '7d' | '30d';

export type NodeFleetHealthState =
  | 'healthy'
  | 'warning'
  | 'critical'
  | 'offline'
  | 'quarantined'
  | 'pending';

export type NodeFleetUptimeSegment =
  | 'online'
  | 'warning'
  | 'offline'
  | 'quarantined'
  | 'untracked';

export interface NodeFleetThresholds {
  cpu_warning_pct: number;
  cpu_critical_pct: number;
  memory_warning_pct: number;
  memory_critical_pct: number;
  storage_warning_pct: number;
  storage_critical_pct: number;
  success_rate_slo_pct: number;
  success_rate_critical_pct?: number;
  latency_warning_ms: number;
}

export interface NodeFleetSummary {
  total_nodes: number;
  online_nodes: number;
  offline_nodes: number;
  pending_nodes: number;
  quarantined_nodes: number;
  anomaly_nodes: number;
  critical_nodes: number;
  warning_nodes: number;
  resource_anomaly_nodes: number;
  high_cpu_nodes: number;
  high_memory_nodes: number;
  high_storage_nodes: number;
  uptime_percent: number | null;
  success_rate_percent: number | null;
  total_requests: number;
  status_4xx_count: number;
  status_5xx_count: number;
  current_rps: number;
  peak_rps: number;
  avg_request_time_ms: number | null;
  p95_request_time_ms: number | null;
  avg_tcp_rtt_ms: number | null;
  p95_tcp_rtt_ms: number | null;
  avg_origin_tcp_rtt_ms: number | null;
  p95_origin_tcp_rtt_ms: number | null;
  avg_cpu_percent: number | null;
  avg_memory_percent: number | null;
  avg_storage_percent: number | null;
  peak_cpu_node?: string;
  peak_cpu_percent?: number | null;
  peak_memory_node?: string;
  peak_memory_percent?: number | null;
  peak_storage_node?: string;
  peak_storage_percent?: number | null;
}

export interface NodeFleetTrendPoint {
  bucket_started_at: string;
  request_count: number;
  rps: number;
  status_4xx_count: number;
  status_5xx_count: number;
  success_rate_percent: number | null;
  error_5xx_percent: number | null;
  error_4xx_percent: number | null;
  avg_request_time_ms: number | null;
  p95_request_time_ms: number | null;
  avg_tcp_rtt_ms: number | null;
  p95_tcp_rtt_ms: number | null;
  avg_origin_tcp_rtt_ms: number | null;
  p95_origin_tcp_rtt_ms: number | null;
  avg_cpu_percent: number | null;
  avg_memory_percent: number | null;
  avg_storage_percent: number | null;
  online_nodes: number;
  tracked_nodes: number;
  has_warning: boolean;
  has_offline: boolean;
}

export interface NodeFleetRow {
  id: number;
  node_id: string;
  name: string;
  ip: string;
  geo_name: string;
  current_version: string;
  status: NodeStatus;
  edge_status: EdgeStatus;
  health_state: NodeFleetHealthState;
  last_seen_at: string;
  active_alert_count: number;
  critical_alert_count: number;
  warning_alert_count: number;
  uptime_percent: number | null;
  uptime_segments: NodeFleetUptimeSegment[];
  uptime_traffic?: Pick<
    NodeFleetTrendPoint,
    'request_count' | 'status_5xx_count'
  >[];
  request_count: number;
  status_4xx_count: number;
  status_5xx_count: number;
  success_rate_percent: number | null;
  current_rps: number;
  rps_sparkline: number[];
  avg_request_time_ms: number | null;
  p95_request_time_ms: number | null;
  avg_tcp_rtt_ms: number | null;
  p95_tcp_rtt_ms: number | null;
  avg_origin_tcp_rtt_ms: number | null;
  p95_origin_tcp_rtt_ms: number | null;
  cpu_usage_percent: number | null;
  memory_usage_percent: number | null;
  storage_usage_percent: number | null;
  net_in: number | null;
  net_out: number | null;
  tcp_connections: number | null;
  udp_connections: number | null;
  edge_connections: number;
  issue_tags: string[];
  tags: NodeTagSummary[];
}

export interface NodeFleetObservability {
  generated_at: string;
  range: NodeFleetRange;
  bucket_seconds: number;
  available_geos: string[];
  thresholds: NodeFleetThresholds;
  summary: NodeFleetSummary;
  trends: NodeFleetTrendPoint[];
  nodes: NodeFleetRow[];
}

export type ProxyRouteConfigSection =
  | 'domains'
  | 'limits'
  | 'proxy'
  | 'performance'
  | 'cache'
  | 'waf'
  | 'pow'
  | 'auth';

export interface ProxyRouteCustomHeader {
  key: string;
  value: string;
}

export interface ProxyRoutePoWListConfig {
  ips: string[];
  ip_cidrs: string[];
  paths: string[];
  path_regexes: string[];
  user_agents: string[];
}

export interface ProxyRoutePoWConfig {
  difficulty: number;
  algorithm: 'fast' | 'slow';
  session_ttl: number;
  challenge_ttl: number;
  whitelist: ProxyRoutePoWListConfig;
  blacklist: ProxyRoutePoWListConfig;
}

/** Route-bound Zone domain as returned by proxy-route APIs. */
export interface ProxyRouteZoneDomain {
  id: number;
  zone_id: number;
  domain: string;
  cert_id: number | null;
}

export type CacheShareScope =
  | 'origin_explicit'
  | 'public_paths'
  | 'edge_protected';

export type CacheQueryMode =
  | 'include_all'
  | 'ignore_all'
  | 'ignore_list'
  | 'include_list';

export interface RouteCacheKeyConfig {
  query_mode?: CacheQueryMode;
  query_params?: string[];
  extra_vary_headers?: string[];
}

export interface RouteSignedURLView {
  enabled: boolean;
  has_secret: boolean;
  paths: string[];
  sign_param: string;
  expires_param: string;
  bind_client_ip: boolean;
  clock_skew_sec: number;
}

export interface RouteSignedURLInput {
  enabled: boolean;
  secret?: string;
  paths?: string[];
  sign_param?: string;
  expires_param?: string;
  bind_client_ip?: boolean;
  clock_skew_sec?: number;
}

export interface RouteCacheAdvancedView {
  cache_key: Required<RouteCacheKeyConfig>;
  signed_url: RouteSignedURLView;
}

export interface RouteCacheAdvancedInput {
  cache_key?: RouteCacheKeyConfig;
  signed_url?: RouteSignedURLInput;
}

export type CachePurgeMode = 'site' | 'prefix' | 'url';

export interface CachePurgePayload {
  host?: string;
  mode: CachePurgeMode;
  target?: string;
}

export interface CachePurgeResult {
  host?: string;
  route_id: number;
  mode: CachePurgeMode;
  target?: string;
  request_id: string;
  purge_generation?: number;
}

export interface CacheAnalyticsFilters {
  node_id?: string;
  host?: string;
  hours?: number;
  limit?: number;
}

export interface CacheAnalyticsSummary {
  total_requests: number;
  eligible_requests: number;
  hit_requests: number;
  local_hit_requests: number;
  mesh_hit_requests: number;
  origin_requests: number;
  miss_requests: number;
  uncached_eligible_requests: number;
  bypass_requests: number;
  total_bytes: number;
  hit_bytes: number;
  overall_hit_rate: number;
  eligible_hit_rate: number;
  bandwidth_hit_rate: number;
  local_hit_share: number;
  mesh_hit_share: number;
}

export interface CacheReasonCount {
  reason: string;
  count: number;
}

export interface CacheOriginResourceRank {
  host: string;
  path: string;
  miss_count: number;
  origin_bytes: number;
  last_reason?: string;
}

export interface CacheAnalyticsResponse {
  hours: number;
  since: string;
  until: string;
  summary: CacheAnalyticsSummary;
  uncached_reasons: CacheReasonCount[];
  repeated_origin_assets: CacheOriginResourceRank[];
}

interface ProxyRouteSiteOIDC {
  source_id: number;
  subjects: string[];
  emails: string[];
}

export interface ProxyRouteItem {
  id: number;
  site_name: string;
  zone_domain_ids: number[];
  zone_domains: ProxyRouteZoneDomain[];
  origin_id: number | null;
  origin_url: string;
  origin_host: string;
  upstreams: string;
  upstream_list: string[];
  enabled: boolean;
  enable_https: boolean;
  enable_http2: boolean;
  redirect_http: boolean;
  limit_conn_per_server: number;
  limit_conn_per_ip: number;
  limit_rate: string;
  limit_req_per_ip: string;
  cache_enabled: boolean;
  cache_policy: string;
  cache_rules: string;
  cache_rule_list: string[];
  cache_share_scope?: CacheShareScope | '';
  cache_public_paths?: string;
  cache_public_path_list?: string[];
  cache_exclude_paths?: string;
  cache_exclude_path_list?: string[];
  cache_purge_generation?: number;
  cache_advanced?: RouteCacheAdvancedView;
  custom_headers: string;
  custom_header_list: ProxyRouteCustomHeader[];
  basic_auth_enabled: boolean;
  site_auth_ttl_hours?: number;
  site_oidc?: ProxyRouteSiteOIDC | null;
  basic_auth_username: string;
  basic_auth_password: string;
  upstream_type: 'direct' | 'tunnel' | 'pages' | 'compute';
  tunnel_id?: number | null;
  tunnel_target_addr?: string;
  tunnel_target_protocol?: string;
  tunnel_options_json?: string;
  pages_project_id?: number | null;
  compute_project_id?: number | null;
  compute_region_id?: number;
  created_at: string;
  updated_at: string;
}

export interface ProxyRouteMutationPayload {
  site_name?: string;
  zone_domain_ids: number[];
  origin_id: number | null;
  origin_url: string;
  origin_scheme: 'http' | 'https';
  origin_address: string;
  origin_port: string;
  origin_uri: string;
  origin_host: string;
  upstreams: string[];
  enabled: boolean;
  enable_https: boolean;
  enable_http2?: boolean;
  redirect_http: boolean;
  limit_conn_per_server?: number;
  limit_conn_per_ip?: number;
  limit_rate?: string;
  limit_req_per_ip?: string;
  cache_enabled: boolean;
  cache_policy: string;
  cache_rules: string[];
  cache_share_scope?: CacheShareScope;
  cache_public_paths?: string[];
  cache_exclude_paths?: string[];
  cache_advanced?: RouteCacheAdvancedInput;
  custom_headers: ProxyRouteCustomHeader[];
  basic_auth_enabled?: boolean;
  site_auth_ttl_hours?: number;
  site_oidc?: ProxyRouteSiteOIDC;
  basic_auth_username?: string;
  basic_auth_password?: string;
  upstream_type?: 'direct' | 'tunnel' | 'pages' | 'compute';
  tunnel_id?: number | null;
  tunnel_target_addr?: string;
  tunnel_target_protocol?: string;
  tunnel_options_json?: string;
  pages_project_id?: number | null;
  compute_project_id?: number | null;
  compute_region_id?: number;
}

export interface ApplyLogItem {
  id: number;
  node_id: string;
  version: string;
  result: 'success' | 'failed' | string;
  message: string;
  checksum: string;
  main_config_checksum: string;
  route_config_checksum: string;
  support_file_count: number;
  created_at: string;
}

export interface ApplyLogList {
  rows: ApplyLogItem[];
  current: number;
  total: number;
  totalPage: number;
}

export interface ApplyLogListQuery {
  node_id?: string;
  pageNo?: number;
  pageSize?: number;
}

export interface ApplyLogCleanupPayload {
  delete_all?: boolean;
  retention_days?: number;
}

export interface ApplyLogCleanupResult {
  delete_all: boolean;
  retention_days: number;
  deleted_count: number;
  cutoff?: string;
}

// ==================== Pages ====================

export interface PagesDeployment {
  id: number;
  project_id: number;
  deployment_number: number;
  checksum: string;
  status: 'uploaded' | 'active';
  file_count: number;
  total_size: number;
  created_by: string;
  source_type: 'manual_upload' | 'manual_url' | 'remote_url' | 'github_release';
  source_label: string;
  trigger_type:
    | 'manual_upload'
    | 'manual_url'
    | 'manual_sync'
    | 'scheduled_auto_update';
  created_at: string;
  activated_at?: string | null;
}

export interface PagesDeploymentFile {
  id: number;
  deployment_id: number;
  path: string;
  size: number;
  checksum: string;
  created_at: string;
}

export interface PagesProject {
  id: number;
  name: string;
  slug: string;
  description: string;
  enabled: boolean;
  spa_fallback_enabled: boolean;
  spa_fallback_path: string;
  api_proxy_enabled: boolean;
  api_proxy_path: string;
  api_proxy_pass: string;
  api_proxy_rewrite: string;
  root_dir?: string;
  entry_file: string;
  active_deployment_id?: number | null;
  ofpd_deployment_id?: number | null;
  active_deployment?: PagesDeployment | null;
  deployment_count: number;
  created_at: string;
  updated_at: string;
}

export interface PagesProjectPayload {
  name: string;
  slug: string;
  description: string;
  enabled: boolean;
  spa_fallback_enabled: boolean;
  spa_fallback_path: string;
  api_proxy_enabled: boolean;
  api_proxy_path: string;
  api_proxy_pass: string;
  api_proxy_rewrite: string;
  root_dir?: string;
  entry_file: string;
}

export interface PagesDeploymentUploadPayload {
  file: File;
  onProgress?: (percent: number) => void;
}

export interface PagesDeploymentUploadFromURLPayload {
  url: string;
}

export type PagesSourceStatus =
  | 'idle'
  | 'checking'
  | 'update_available'
  | 'syncing'
  | 'failed'
  | 'attention';

export type PagesGitHubReleaseSelector = 'latest' | 'tag';

export interface PagesSourceRevision {
  revision: string;
  label: string;
  asset_name?: string;
}

interface PagesSourceRuntimeView {
  sync_status?: PagesSourceStatus;
  update_available?: boolean;
  last_seen?: PagesSourceRevision;
  last_applied?: PagesSourceRevision;
  last_checked_at?: string | null;
  last_synced_at?: string | null;
  next_check_at?: string | null;
  last_error?: string;
}

export interface PagesManualSource {
  source_type: 'manual';
}

export interface PagesRemoteURLSource extends PagesSourceRuntimeView {
  source_type: 'remote_url';
  remote_url: string;
  allow_insecure?: boolean;
}

interface PagesGitHubReleaseSourceBase extends PagesSourceRuntimeView {
  source_type: 'github_release';
  github_repository: string;
  asset_name: string;
}

interface PagesGitHubLatestReleaseSource extends PagesGitHubReleaseSourceBase {
  release_selector: 'latest';
  release_tag?: '';
  auto_update_enabled: boolean;
  check_interval_minutes: number;
}

interface PagesGitHubTagReleaseSource extends PagesGitHubReleaseSourceBase {
  release_selector: 'tag';
  release_tag: string;
  auto_update_enabled: false;
  check_interval_minutes?: 0;
}

export type PagesGitHubReleaseSource =
  | PagesGitHubLatestReleaseSource
  | PagesGitHubTagReleaseSource;

/**
 * 部署源使用判别联合，后续仓库构建来源只需增加独立 git_repository variant，
 * 不需要向 Remote 或 GitHub Release 填入构建字段。
 */
export type PagesSource =
  | PagesManualSource
  | PagesRemoteURLSource
  | PagesGitHubReleaseSource;

export interface PagesRemoteSourceUpdatePayload {
  source_type: 'remote_url';
  remote_url: string;
  allow_insecure?: boolean;
}

interface PagesGitHubSourceUpdateBase {
  source_type: 'github_release';
  repository_url: string;
  asset_name: string;
}

export interface PagesGitHubLatestSourceUpdatePayload
  extends PagesGitHubSourceUpdateBase {
  release_selector: 'latest';
  release_tag: '';
  auto_update_enabled: boolean;
  check_interval_minutes: number;
}

export interface PagesGitHubTagSourceUpdatePayload
  extends PagesGitHubSourceUpdateBase {
  release_selector: 'tag';
  release_tag: string;
  auto_update_enabled: false;
  check_interval_minutes: 0;
}

export type PagesGitHubSourceUpdatePayload =
  | PagesGitHubLatestSourceUpdatePayload
  | PagesGitHubTagSourceUpdatePayload;

/**
 * Source 更新请求保持 Provider 判别联合；未来仓库拉取构建使用独立 git_repository variant，
 * 不向 Remote URL 或 GitHub Release payload 混入构建字段。
 */
export type PagesSourceUpdatePayload =
  | PagesRemoteSourceUpdatePayload
  | PagesGitHubSourceUpdatePayload;

export interface PagesSourceActionPayload {
  confirmed_revision?: string;
}

export interface PagesSourceActionReceipt {
  task_id: string;
  execution_id: string;
  action: 'check' | 'sync';
}

export interface PagesSourceUpdateResult {
  source: PagesSource;
  check_task: PagesSourceActionReceipt | null;
  warning: string;
}

// ==================== Origins ====================

export interface OriginItem {
  id: number;
  name: string;
  address: string;
  remark: string;
  route_count: number;
  created_at: string;
  updated_at: string;
}

export interface OriginRouteSummary {
  id: number;
  domain: string;
  origin_url: string;
  enabled: boolean;
  updated_at: string;
}

export interface OriginDetail extends OriginItem {
  routes: OriginRouteSummary[];
}

export interface OriginMutationPayload {
  name: string;
  address: string;
  remark: string;
}

// ==================== Access Logs ====================

export interface AccessLogFilters {
  node_id?: string;
  remote_addr?: string;
  host?: string;
  path?: string;
  status_code?: number;
  since?: string;
  until?: string;
  p?: number;
  page_size?: number;
  sort_by?: string;
  sort_order?: 'asc' | 'desc';
}

export interface AccessLogOverviewFilters {
  node_id?: string;
  host?: string;
  hosts?: string[];
  hours?: number;
  bucket_minutes?: number;
}

export interface AccessLogOverviewMetricPoint {
  bucket_started_at: string;
  value: number;
}

export interface AccessLogOverview {
  generated_at: string;
  hours: number;
  bucket_minutes?: number;
  summary: {
    total_requests: number;
    total_visits: number;
    bandwidth_served: number;
  };
  trends: {
    requests: AccessLogOverviewMetricPoint[];
    visits: AccessLogOverviewMetricPoint[];
    bandwidth: AccessLogOverviewMetricPoint[];
  };
  top_paths: DistributionItem[];
  top_hosts: DistributionItem[];
  top_ips: DistributionItem[];
  device_types: DistributionItem[];
  top_browsers: DistributionItem[];
  top_operating_systems: DistributionItem[];
  top_user_agents: DistributionItem[];
  status_codes: DistributionItem[];
}

export interface AccessLogItem {
  failure?: {
    reason: string;
    origin?: string;
    attempts?: number;
  };
  id: string;
  node_id: string;
  node_name: string;
  logged_at: string;
  remote_addr: string;
  region: string;
  host: string;
  path: string;
  user_agent: string;
  cache_status: string;
  cache_reason?: string;
  status_code: number;
  bytes_sent: number;
  request_length: number;
  request_time_ms: number;
  tcp_rtt_us?: number;
  created_at: string;
}

export interface AccessLogList {
  items: AccessLogItem[];
  page: number;
  page_size: number;
  has_more: boolean;
  total_record: number;
  total_ip: number;
}

export interface RequestFilters
  extends Omit<AccessLogFilters, 'sort_by' | 'sort_order'> {
  status_class?: '1xx' | '2xx' | '3xx' | '4xx' | '5xx';
  request_id?: string;
  event_id?: string;
  site_route_id?: string;
  exact_host?: string;
  http_method?: string;
  waf_action?: 'all' | 'none' | 'blocked' | 'observed';
  detail_state?:
    | 'available'
    | 'collected'
    | 'disabled'
    | 'not_observed'
    | 'over_limit';
  rule_id?: number;
  trend?: boolean;
}

export interface AssessmentSignal {
  category: string;
  taxonomy: string;
  points: number;
  episodes: number;
  events: number;
  targets?: number;
  last_seen?: string;
}

export interface IntelligenceStatus {
  replaying?: boolean;
  replay_at?: string;
  paused: boolean;
  enabled: boolean;
  capture: boolean;
  retention_days: number;
  detector_running: boolean;
  scorer_running: boolean;
  failed: boolean;
  processing: boolean;
  processed: number;
  total: number;
  rate: number;
  eta_seconds: number | null;
  database: string;
  tables: string[];
  findings: {
    remote_addr: string;
    score: number;
    eligible: number;
    observed: number;
    episodes: number;
    mixed_traffic?: boolean;
    signals?: AssessmentSignal[];
    window_truncated?: boolean;
    model_version: string;
    assessed_at: string;
    last_hit: string;
  }[];
}

export interface IPProfileFilters {
  remote_addr?: string;
  waf_action?: 'all' | 'blocked' | 'observed';
  p?: number;
  page_size?: number;
  hours?: number;
  until?: string;
}
export interface IPProfile extends AccessLogIPSummaryItem {
  groups?: { id: number; name: string }[];
  assessment: {
    status: 'scored' | 'pending' | 'insufficient' | 'unavailable';
    score: number | null;
    confidence: number | null;
    model_version?: string;
    assessed_at?: string;
    episodes?: number;
    mixed_traffic?: boolean;
    signals?: AssessmentSignal[];
    window_truncated?: boolean;
    eligible?: number;
    observed?: number;
  };
}
export interface IPProfilePage
  extends Pick<
    AccessLogIPSummaryList,
    'page' | 'page_size' | 'total_ip' | 'has_more'
  > {
  items: IPProfile[];
  since: string;
  until: string;
}
export interface IPProfileStats {
  remote_addr: string;
  since: string;
  until: string;
  requests: number;
  server_errors: number;
  bytes_in: number;
  bytes_out: number;
  unique_hosts: number;
  unique_paths: number;
  top_hosts: { value: string; requests: number }[];
  top_paths: { value: string; requests: number }[];
  trend: NonNullable<RequestPage['trend']>;
  bucket_seconds: number;
}
export interface TemporalFilters {
  remote_addr: string;
  site_route_id?: string;
  exact_host?: string;
  request_id?: string;
  since?: string;
  until?: string;
  before?: string;
  before_id?: string;
}
export interface TemporalObservation {
  evidence_id: string;
  scenario: string;
  scenario_version: string;
  host: string;
  site_route_id: string;
  start: string;
  end: string;
  available_at: string;
  event_count: number;
  request_ids: string[];
}
export interface TemporalPage {
  since: string;
  until: string;
  items: TemporalObservation[];
  has_more: boolean;
}
export interface IncidentFilters {
  state?: 'ongoing' | 'ended';
  hours?: number;
  until?: string;
  p?: number;
  page_size?: number;
}
export interface SecurityIncident {
  site_route_id: string;
  host: string;
  remote_addr: string;
  region: string;
  first: string;
  last: string;
  until: string;
  ongoing: boolean;
  requests: number;
  blocked: number;
  detection_count: number;
  detections_truncated: boolean;
}
interface SecurityPage {
  as_of: string;
  gap_seconds: number;
  page: number;
  page_size: number;
  has_more: boolean;
}
export interface IncidentPage extends SecurityPage {
  items: SecurityIncident[];
  since: string;
  until: string;
}
export interface SitePosturePage extends SecurityPage {
  sites: number;
  active_sites: number;
  quiet_sites: number;
  ongoing: number;
  blocked: number;
  outside_roster: number;
  items: {
    site_route_id: string;
    name: string;
    ongoing: number;
    blocked: number;
    requests: number;
    last?: string;
  }[];
}

export interface RequestSummary extends AccessLogItem {
  request_id?: string;
  http_method?: string;
  started_at_unix_us?: number;
  client_ip_source?: string;
  peer_addr?: string;
  site_route_id?: string;
  waf_action?: string;
  detail_state?: Exclude<RequestFilters['detail_state'], 'available'>;
  detection_count: number;
  detections_truncated: boolean;
  detections?: {
    event_id: string;
    ordinal: number;
    flow_id: string;
    flow_name?: string;
    flow_node_id: string;
    flow_node_name?: string;
    flow_node_type?: string;
    reason: string;
    attack_group_id?: string;
    attack_group_name?: string;
    rule_id?: number;
    rule_level?: string;
  }[];
  decision?: {
    actual_action?: string;
    display_score?: number;
    score_complete?: boolean;
    raw_units?: number;
    raw_block_boundary?: number;
    family_contributions?: { family_id: string; units: number }[];
  };
}

export interface RequestPage extends Omit<AccessLogList, 'items'> {
  items: RequestSummary[];
  trend?: { at: string; requests: number; security_hits: number }[];
  bucket_seconds?: number;
}

export interface RequestDetail {
  query?: string;
  query_truncated?: boolean;
  headers: { name: string; value: string | null }[] | null;
  headers_truncated: boolean;
  body_state:
    | 'absent'
    | 'not_observed'
    | 'over_limit'
    | 'withheld'
    | 'projected';
  body: string | null;
  body_encoding?: 'utf8' | 'base64';
  body_truncated?: boolean;
}

export interface FoldedAccessLogFilters extends AccessLogFilters {
  fold_minutes: 3 | 5;
}

export interface FoldedAccessLogItem {
  bucket_started_at: string;
  request_count: number;
  unique_ip_count: number;
  unique_host_count: number;
  success_count: number;
  client_error_count: number;
  server_error_count: number;
}

export interface FoldedAccessLogList {
  items: FoldedAccessLogItem[];
  page: number;
  page_size: number;
  has_more: boolean;
  total_bucket: number;
  total_record: number;
  total_ip: number;
  fold_minutes: number;
}

export interface FoldedAccessLogIPFilters extends FoldedAccessLogFilters {
  bucket_started_at: string;
}

export interface FoldedAccessLogIPItem {
  remote_addr: string;
  request_count: number;
  success_count: number;
  client_error_count: number;
  server_error_count: number;
  last_seen_at: string;
}

export interface FoldedAccessLogIPList {
  items: FoldedAccessLogIPItem[];
  page: number;
  page_size: number;
  has_more: boolean;
  total_ip: number;
  bucket_started_at: string;
  fold_minutes: number;
  sort_by: string;
  sort_order: 'asc' | 'desc';
}

export interface AccessLogIPSummaryFilters {
  node_id?: string;
  remote_addr?: string;
  host?: string;
  hours?: number;
  since?: string;
  until?: string;
  p?: number;
  page_size?: number;
  sort_by?: string;
  sort_order?: 'asc' | 'desc';
}

export interface AccessLogIPSummaryItem {
  remote_addr: string;
  region?: string;
  total_requests: number;
  success_2xx_count: number;
  success_ratio: number;
  bytes_received: number;
  bytes_sent: number;
  /** @deprecated always 0 */
  recent_requests?: number;
  last_seen_at: string;
}

export interface AccessLogIPSummaryList {
  items: AccessLogIPSummaryItem[];
  page: number;
  page_size: number;
  has_more: boolean;
  total_ip: number;
  hours: number;
  since: string;
  until?: string;
  sort_by: string;
  sort_order: 'asc' | 'desc';
}

export interface AccessLogIPTrendFilters {
  node_id?: string;
  remote_addr: string;
  host?: string;
  hours?: number;
  bucket_minutes?: number;
}

export interface AccessLogIPTrendPoint {
  bucket_started_at: string;
  request_count: number;
}

export interface AccessLogIPTrend {
  remote_addr: string;
  hours: number;
  bucket_minutes: number;
  points: AccessLogIPTrendPoint[];
}

export interface AccessLogIPAnalysisFilters {
  node_id?: string;
  remote_addr: string;
  host?: string;
  hours?: number;
}

export interface AccessLogIPAnalysis {
  remote_addr: string;
  hours: number;
  generated_at: string;
  summary: {
    total_requests: number;
    error_count: number;
    bandwidth_served: number;
    bytes_received: number;
    unique_hosts: number;
    unique_paths: number;
  };
  top_paths: DistributionItem[];
  top_hosts: DistributionItem[];
  status_codes: DistributionItem[];
  top_user_agents: DistributionItem[];
  device_types: DistributionItem[];
  top_browsers: DistributionItem[];
}

export interface AccessLogCleanupPayload {
  retention_days: number;
}

export interface AccessLogCleanupResult {
  retention_days: number;
  deleted_count: number;
  cutoff: string;
}

// ==================== Options (Performance) ====================

export interface OptionItem {
  key: string;
  value: string;
}

export interface OptionBatchPayload {
  options: OptionItem[];
}

export interface GeoIPLookupResult {
  provider: string;
  ip: string;
  iso_code: string;
  name: string;
  latitude?: number | null;
  longitude?: number | null;
}

export interface OpenFlarePublicStatus {
  version: string;
  start_time: number;
  server_address: string;
  system_name: string;
}

export interface IPMatchConfig {
  ips: string[];
  cidrs: string[];
  ip_group_ids: number[];
}

export interface GeoMatchConfig {
  countries: string[];
  regions: string[];
}

export interface PoWNodeConfig {
  algorithm: 'fast' | 'slow';
  difficulty: number;
  session_ttl: number;
  challenge_ttl: number;
}

export interface BlockNodeConfig {
  status_code: number;
  response_body: string;
}

export interface UACheckConfig {
  require_ua: boolean;
  browsers: string[];
  operating_systems: string[];
  match_mode: 'and' | 'or';
  block_common_bots: boolean;
  block_abnormal_ua: boolean;
  block_custom_ua: boolean;
  custom_ua_patterns: string[];
}

export interface SecurityCheckConfig {
  attack_group_id?: number;
  sql_injection?: boolean;
  path_traversal?: boolean;
  command_injection?: boolean;
  xss?: boolean;
  ssrf?: boolean;
  file_inclusion?: boolean;
  malicious_upload?: boolean;
  xxe?: boolean;
  crlf_injection?: boolean;
}

export type WAFRuleNode =
  | {
      id: string;
      type: 'start';
      label?: string;
      position: XYPosition;
      config: Record<string, never>;
    }
  | {
      id: string;
      type: 'ip_match';
      label?: string;
      position: XYPosition;
      config: IPMatchConfig;
    }
  | {
      id: string;
      type: 'geo_match';
      label?: string;
      position: XYPosition;
      config: GeoMatchConfig;
    }
  | {
      id: string;
      type: 'ua_check';
      label?: string;
      position: XYPosition;
      config: UACheckConfig;
    }
  | {
      id: string;
      type: 'security_check';
      label?: string;
      position: XYPosition;
      config: SecurityCheckConfig;
    }
  | {
      id: string;
      type: 'pow';
      label?: string;
      position: XYPosition;
      config: PoWNodeConfig;
    }
  | {
      id: string;
      type: 'allow';
      label?: string;
      position: XYPosition;
      config: Record<string, never>;
    }
  | {
      id: string;
      type: 'block';
      label?: string;
      position: XYPosition;
      config: BlockNodeConfig;
    };

export interface WAFRuleEdge {
  id: string;
  source: string;
  source_handle: string;
  target: string;
}

export interface WAFRuleGraph {
  schema_version: number;
  nodes: WAFRuleNode[];
  edges: WAFRuleEdge[];
}

export interface WAFRule {
  id: number;
  name: string;
  enabled: boolean;
  is_global: boolean;
  graph: WAFRuleGraph;
  revision: number;
  applied_site_ids: number[];
  applied_site_count: number;
  created_at: string;
  updated_at: string;
}

export interface WAFRuleGroupSite {
  id: number;
  site_name: string;
  domains: string[];
}

/** @deprecated Legacy fixed-chain rule shape retained for untouched binding consumers. */
export interface WAFRuleGroup extends WAFRule {
  block_status_code: number;
  block_response_body: string;
  ip_whitelist: string[];
  ip_blacklist: string[];
  ip_whitelist_group_ids: number[];
  ip_blacklist_group_ids: number[];
  country_whitelist: string[];
  country_blacklist: string[];
  region_whitelist: string[];
  region_blacklist: string[];
  pow_enabled: boolean;
  pow_config: ProxyRoutePoWConfig;
}

export interface WAFCreateRulePayload {
  name: string;
}

export interface WAFSaveRuleGraphPayload {
  revision: number;
  graph: WAFRuleGraph;
}

export interface WAFUpdateRuleMetaPayload {
  name: string;
  enabled: boolean;
}

export interface WAFRuleGroupPayload {
  name: string;
  enabled: boolean;
  block_status_code: number;
  block_response_body: string;
  ip_whitelist: string[];
  ip_blacklist: string[];
  ip_whitelist_group_ids: number[];
  ip_blacklist_group_ids: number[];
  country_whitelist: string[];
  country_blacklist: string[];
  region_whitelist: string[];
  region_blacklist: string[];
  pow_enabled: boolean;
  pow_config: ProxyRoutePoWConfig;
}

export interface WAFSiteRuleGroups {
  route_id: number;
  global_rule_group: WAFRule | null;
  rule_groups: WAFRule[];
  applied_rule_groups: WAFRule[];
  applied_ids: number[];
}

export type WAFIPGroupType = 'manual' | 'automatic' | 'subscription';
export type WAFIPGroupSubscriptionFormat = 'text' | 'json';

export interface WAFIPGroupExtIP {
  score?: number;
  confidence?: number;
  ip: string;
  captured_at: string;
}

export interface WAFIPGroup {
  member_countries?: Record<string, string>;
  builtin_key?: string;
  id: number;
  name: string;
  type: WAFIPGroupType;
  enabled: boolean;
  ip_list: string[];
  auto_config: Record<string, unknown>;
  ext_ips?: WAFIPGroupExtIP[];
  subscription_url: string;
  subscription_format: WAFIPGroupSubscriptionFormat;
  subscription_mapping_rule: string;
  sync_interval_minutes: number;
  last_synced_at?: string;
  next_sync_at?: string;
  last_sync_status: string;
  last_sync_message: string;
  referenced_by_rule_count: number;
  created_at: string;
  updated_at: string;
}

export interface WAFIPGroupPayload {
  name: string;
  type: WAFIPGroupType;
  enabled: boolean;
  ip_list: string[];
  auto_config: Record<string, unknown>;
  subscription_url: string;
  subscription_format: WAFIPGroupSubscriptionFormat;
  subscription_mapping_rule: string;
  sync_interval_minutes: number;
}

export interface WAFIPGroupSyncResult {
  group: WAFIPGroup;
  ip_count: number;
  synced_at: string;
  next_sync_at: string;
  status: string;
  message: string;
}

export interface WAFIPGroupAutoTestPayload {
  auto_config: Record<string, unknown>;
}

export interface WAFIPGroupAutoTestResult {
  matched_ips: string[];
  matched_count: number;
  lookback: string;
  rule_count: number;
  tested_at: string;
}

export interface DashboardTraffic {
  request_count: number;
  status_4xx_count?: number;
  unique_visitors: number;
  error_count: number;
  bytes_provided?: number;
  bytes_received?: number;
  estimated_qps: number;
  reported_nodes: number;
}

export interface DistributionItem {
  key: string;
  value: number;
}

export type CompactDistributionItem = [string, number];

export interface TrafficTrendPoint {
  bucket_started_at: string;
  request_count: number;
  error_count: number;
  unique_visitor_count: number;
  status_2xx_count: number;
  status_4xx_count: number;
  status_5xx_count: number;
}

export interface CapacityTrendPoint {
  bucket_started_at: string;
  average_cpu_usage_percent: number;
  average_memory_usage_percent: number;
  reported_nodes: number;
}

export interface NetworkTrendPoint {
  bucket_started_at: string;
  /** L1 接收数据 sum(request_length) */
  bytes_received: number;
  /** L1 已提供数据 sum(bytes_sent) */
  bytes_provided: number;
  reported_nodes: number;
}

export interface DiskIOTrendPoint {
  bucket_started_at: string;
  disk_read_bytes: number;
  disk_write_bytes: number;
  reported_nodes: number;
}

export interface TrafficDistributions {
  status_codes: DistributionItem[];
  top_domains: DistributionItem[];
  source_countries: DistributionItem[];
}

export interface DashboardDistributions extends TrafficDistributions {
  top_paths: DistributionItem[];
  top_browsers: DistributionItem[];
  top_operating_systems: DistributionItem[];
  top_user_agents: DistributionItem[];
}

export interface DashboardCountryLatency {
  region: string;
  request_count: number;
  avg_request_time_ms: number;
  avg_tcp_rtt_ms: number;
}

export type CompactDashboardCountryLatency = [string, number, number, number];

export interface DashboardTrends {
  traffic_24h: TrafficTrendPoint[];
  capacity_24h: CapacityTrendPoint[];
  network_24h: NetworkTrendPoint[];
}

export interface DashboardNodeHealth {
  id: number;
  node_id: string;
  name: string;
  geo_name: string;
  geo_latitude?: number | null;
  geo_longitude?: number | null;
  status: NodeStatus;
  edge_status: EdgeStatus;
  current_version: string;
  last_seen_at: string;
  active_event_count: number;
  cpu_usage_percent: number;
  memory_usage_percent: number;
  storage_usage_percent: number;
  request_count: number;
  error_count: number;
  unique_visitor_count: number;
}

export interface DashboardOverview {
  traffic: DashboardTraffic;
  distributions: DashboardDistributions;
  country_latencies: DashboardCountryLatency[];
  trends: DashboardTrends;
  nodes: DashboardNodeHealth[];
}

export type CompactTrafficTrendPoint = [
  string,
  number,
  number,
  number,
  number,
  number,
  number,
];
export type CompactCapacityTrendPoint = [string, number, number, number];
/** [bucket, bytes_received, bytes_provided, reported_nodes] */
export type CompactNetworkTrendPoint = [string, number, number, number];
export type CompactDashboardNodeHealth = [
  number,
  string,
  string,
  string,
  number | null,
  number | null,
  DashboardNodeHealth['status'],
  DashboardNodeHealth['edge_status'],
  string,
  string,
  number,
  number,
  number,
  number,
  number,
  number,
  number,
];

export interface DashboardOverviewCompact {
  traffic: DashboardTraffic;
  distributions: {
    status_codes: CompactDistributionItem[];
    top_domains: CompactDistributionItem[];
    source_countries: CompactDistributionItem[];
    top_paths?: CompactDistributionItem[];
    top_browsers?: CompactDistributionItem[];
    top_operating_systems?: CompactDistributionItem[];
    top_user_agents?: CompactDistributionItem[];
  };
  country_latencies: CompactDashboardCountryLatency[];
  traffic_24h: CompactTrafficTrendPoint[];
  capacity_24h: CompactCapacityTrendPoint[];
  network_24h: CompactNetworkTrendPoint[];
  nodes: CompactDashboardNodeHealth[];
}

export interface DashboardPressure {
  generated_at: string;
  bucket_start: number;
  bucket_seconds: number;
  buckets: [requests: number, uniqueIPs: number][];
  top_hosts: DistributionItem[];
  top_ips: DistributionItem[];
}

export interface DashboardPressureCompact
  extends Omit<DashboardPressure, 'top_hosts' | 'top_ips'> {
  top_hosts: CompactDistributionItem[];
  top_ips: CompactDistributionItem[];
}

export interface DashboardStreamHandlers {
  onOverview: (overview: DashboardOverview) => void;
  onPressure: (pressure: DashboardPressure) => void;
  onError: (section?: 'overview' | 'pressure', reconnecting?: boolean) => void;
}

// ==================== Websites / TLS / DNS ====================

export interface ZoneItem {
  id: number;
  domain: string;
  /** Present on list API; may be omitted on nested zone objects. */
  domain_count?: number;
  created_at: string;
  updated_at: string;
}

export interface ZoneMutationPayload {
  domain: string;
}

export interface ZoneDomainItem {
  id: number;
  zone_id: number;
  proxy_route_id: number | null;
  domain: string;
  cert_id: number | null;
  created_at: string;
  updated_at: string;
}

export interface ZoneDomainMutationPayload {
  domain: string;
  cert_id: number | null;
}

export interface ZoneDomainCleanupResult {
  deleted_count: number;
}

export interface ZoneOverview {
  zone: ZoneItem;
  domains: ZoneDomainItem[];
}

export type ZoneStatsRange = '24h' | '7d' | '30d';

export interface ZoneStatsPoint {
  bucket_started_at: string;
  request_count: number;
  unique_visitors: number;
  bytes_sent: number;
}

export interface ZoneStats {
  range: ZoneStatsRange;
  range_hours: number;
  window_started_at: string;
  window_ended_at: string;
  bucket_minutes: number;
  unique_visitors: number;
  request_count: number;
  bytes_sent: number;
  domain_count: number;
  available: boolean;
  series: ZoneStatsPoint[];
}

export type CloudflareConnectionSource = 'dns_account' | 'standalone';
export type CloudflareSyncStatus = 'pending' | 'syncing' | 'ok' | 'error';

export interface CloudflareConnection {
  configured: boolean;
  ready: boolean;
  source: CloudflareConnectionSource | '';
  dns_account_id: number | null;
  status: string;
  verified_at: string | null;
}

export interface CloudflareConnectionPayload {
  source: CloudflareConnectionSource;
  dns_account_id: number;
  api_token: string;
}

export interface CloudflareNodeOption {
  id: number;
  name: string;
  ip: string;
}

export interface CloudflareGroup {
  id: number;
  name: string;
  target_mode: 'node' | 'custom' | 'smartdns';
  record_type: 'CNAME' | 'A' | 'AAAA';
  record_content: string;
  smartdns_policy_id?: number | null;
  smartdns_policy_name?: string;
  smartdns_target_host?: string;
  primary_node: CloudflareNodeOption;
  backup_node: CloudflareNodeOption | null;
  active_node: CloudflareNodeOption;
  /** 1 表示自动，手动 TTL 为 60..86400 秒。 */
  ttl: number;
  default_proxied: boolean;
  enabled: boolean;
  member_count: number;
  created_at: string;
  updated_at: string;
}

export interface CloudflareGroupPayload {
  name: string;
  target_mode: 'node' | 'custom' | 'smartdns';
  record_type: 'CNAME' | 'A' | 'AAAA';
  record_content: string;
  smartdns_policy_id?: number | null;
  smartdns_target_host?: string;
  primary_node_id: number;
  backup_node_id: number | null;
  /** 省略时保留旧调用方行为；1 表示自动，手动为 60..86400 秒。 */
  ttl?: number;
  default_proxied: boolean;
  enabled: boolean;
}

export interface CloudflareMember {
  id: number;
  group_id: number;
  zone_domain_id: number;
  domain: string;
  zone_id: number;
  proxied: boolean;
  desired_ip: string;
  sync_status: CloudflareSyncStatus;
  last_error: string;
  synced_at: string | null;
}

export interface CloudflareMemberCreatePayload {
  zone_domain_id: number;
  proxied?: boolean;
}

export interface CloudflareGroupDetail {
  group: CloudflareGroup;
  members: CloudflareMember[];
}

export interface CloudflareAvailableDomain {
  id: number;
  zone_id: number;
  domain: string;
  /** Zone apex / root domain used for hierarchical grouping. */
  zone_domain: string;
}

export interface CloudflareOverview {
  dns_ready?: boolean;
  connection: CloudflareConnection;
  group_count: number;
  member_count: number;
  ok_count: number;
  pending_count: number;
  error_count: number;
}

export interface CloudflareSyncReceipt {
  task_id: string;
}

export interface TlsCertificateItem {
  id: number;
  name: string;
  cert_pem?: string;
  key_pem?: string;
  provider: string;
  acme_account_id: number;
  dns_account_id: number;
  key_algorithm: string;
  auto_renew: boolean;
  primary_domain: string;
  other_domains: string;
  disable_cname: boolean;
  skip_dns: boolean;
  dns1: string;
  dns2: string;
  apply_status: string;
  apply_message: string;
  not_before: string;
  not_after: string;
  remark: string;
  created_at: string;
  updated_at: string;
}

export interface TlsCertificateListItem extends TlsCertificateItem {
  leaf_key_algorithm?: string;
  dns_names: string[];
}

export interface TlsCertificateDetailItem extends TlsCertificateItem {
  linked_domains?: number;
  cert_pem?: never;
  key_pem?: never;
}

export interface TlsCertificateContentItem extends TlsCertificateItem {
  cert_pem: string;
  key_pem: string;
}

export interface TlsCertificateMutationPayload {
  name: string;
  cert_pem: string;
  key_pem: string;
  remark: string;
}

export interface TlsCertificateApplyPayload {
  name: string;
  remark: string;
  acme_account_id: number;
  dns_account_id: number;
  key_algorithm: string;
  auto_renew: boolean;
  primary_domain: string;
  other_domains: string;
  disable_cname: boolean;
  skip_dns: boolean;
  dns1: string;
  dns2: string;
}

export interface TlsCertificateFileImportPayload {
  name: string;
  remark: string;
  certFile: File;
  keyFile: File;
}

export interface AcmeAccountItem {
  id: number;
  email: string;
  url: string;
  created_at: string;
  updated_at: string;
}

export type DnsProvider = 'cloudflare' | 'alidns' | 'tencentcloud';

export interface DnsAccountItem {
  id: number;
  name: string;
  type: DnsProvider;
  scopes: { id: string; name: string }[] | null;
  verification_status: '' | 'ready' | 'error';
  last_checked_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface DnsAccountMutationPayload {
  name: string;
  type: string;
  authorization: string;
}

// ==================== Tunnel / Rathole ====================

export type TunnelTransport = 'auto' | 'noise' | 'websocket' | 'tls' | 'tcp';

export interface TunnelBinaryUpdateInput {
  channel?: ReleaseChannel | '';
  tag_name?: string;
}

export interface TunnelInput {
  region_id?: number;
  name: string;
  description?: string;
  ha_relay_count?: number;
  client_proxy_url?: string;
  allowed_target_cidrs?: string[];
  blocked_target_cidrs?: string[];
  max_connectors?: number;
  enabled?: boolean;
  auto_update_enabled?: boolean;
  update_channel?: ReleaseChannel | '';
  update_tag?: string;
  metadata?: Record<string, unknown>;
}

export interface TunnelServiceInput {
  name: string;
  service_type: 'tcp' | 'udp';
  edge_node_id?: number;
  listen_port: number;
  target_addr: string;
  enabled?: boolean;
  options?: Record<string, unknown>;
}

export interface TunnelConnectedRelayReport {
  relay_id: number;
  relay_public_id?: string;
  service_name: string;
  transport: string;
  state: string;
  rtt_ms: number;
  active_streams: number;
}

export interface TunnelConnectorView {
  id: number;
  connector_id: string;
  tunnel_id: number;
  hostname: string;
  os_arch: string;
  public_ip: string;
  version: string;
  engine_version: string;
  contract_version: number;
  capabilities: string[];
  applied_revision: number;
  status: string;
  effective_status: string;
  ws_connected: boolean;
  last_error: string;
  connected_relays: TunnelConnectedRelayReport[];
  draining: boolean;
  revoked_at?: string | null;
  last_seen_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface TunnelAttachmentView {
  edge_node_id?: number;
  primary_link?: boolean;
  id: number;
  tunnel_id: number;
  connector_id: string;
  edge_name: string;
  edge_public_id: string;
  service_name: string;
  transport: string;
  state: string;
  rtt_ms: number;
  active_streams: number;
  relay_verified_at?: string | null;
  lease_expires_at?: string | null;
  updated_at: string;
}

export interface TunnelServiceView {
  id: number;
  tunnel_id: number;
  name: string;
  service_type: 'tcp' | 'udp';
  edge_node_id?: number;
  listen_port: number;
  target_addr: string;
  enabled: boolean;
  options: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface TunnelBoundRouteView {
  route_id: number;
  site_name: string;
  domains: string[];
  enabled: boolean;
  tunnel_target_addr: string;
  tunnel_target_protocol: string;
}

export interface TunnelView {
  region_id?: number | null;
  id: number;
  tunnel_id: string;
  name: string;
  description: string;
  owner_user_id?: string;
  ha_relay_count: number;
  client_proxy_url: string;
  allowed_target_cidrs: string[];
  blocked_target_cidrs: string[];
  max_connectors: number;
  enabled: boolean;
  config_revision: number;
  status: string;
  online_connectors: number;
  active_attachments: number;
  bound_routes_count: number;
  auto_update_enabled: boolean;
  update_requested: boolean;
  update_channel: string;
  update_tag: string;
  quarantined_at?: string | null;
  quarantine_reason: string;
  metadata: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface TunnelDeployView {
  tunnel: TunnelView;
  access_token: string;
  bootstrap_token: string;
  server_url: string;
  deploy_command: string;
}

export interface TunnelIngressEdgeView {
  id: number;
  name: string;
  address: string;
  port: number;
}

export interface TunnelDetailView {
  ingress_edges: TunnelIngressEdgeView[];
  tunnel: TunnelView;
  connectors: TunnelConnectorView[];
  attachments: TunnelAttachmentView[];
  services: TunnelServiceView[];
  bound_routes: TunnelBoundRouteView[];
}

export interface TunnelTopologyView {
  tunnels: TunnelView[];
  connectors: TunnelConnectorView[];
  attachments: TunnelAttachmentView[];
}

export interface TunnelReleaseInfo {
  tag_name: string;
  body: string;
  html_url: string;
  published_at: string;
  channel: ReleaseChannel;
  prerelease: boolean;
}

export type NetToolsPingProtocol = 'icmp' | 'tcp' | 'http';
export type NetToolsTracerouteProtocol = 'icmp' | 'udp' | 'tcp';
export type NetToolsTaskStatus = 'running' | 'completed' | 'timeout';
export type NetToolsNodeResultStatus =
  | 'pending'
  | 'completed'
  | 'failed'
  | 'offline'
  | 'timeout';

export interface NetToolsPingPayload {
  target: string;
  protocol: NetToolsPingProtocol;
  port?: number;
  count?: number;
  interval_ms?: number;
  timeout_ms?: number;
  node_ids?: string[];
}

export interface NetToolsPingSample {
  seq: number;
  rtt_ms: number;
  success: boolean;
}

export interface NetToolsPingBatchResult {
  protocol: string;
  target: string;
  resolved_ip?: string;
  sent: number;
  received: number;
  loss_rate: number;
  min_ms: number;
  avg_ms: number;
  max_ms: number;
  p95_ms: number;
  jitter_ms: number;
  samples: NetToolsPingSample[];
  error?: string;
}

export interface NetToolsTraceroutePayload {
  target: string;
  protocol: NetToolsTracerouteProtocol;
  port?: number;
  max_hops?: number;
  probes_per_hop?: number;
  timeout_ms?: number;
  node_ids?: string[];
}

export interface NetToolsTracerouteProbe {
  seq: number;
  ip?: string;
  rtt_ms?: number;
}

export interface NetToolsTracerouteHop {
  ttl: number;
  ip?: string;
  alt_ips?: string[];
  sent: number;
  recv: number;
  loss_pct: number;
  min_ms?: number;
  avg_ms?: number;
  max_ms?: number;
  jitter_ms?: number;
  probes: NetToolsTracerouteProbe[];
  country_iso?: string;
  city_name?: string;
  asn?: number;
  asn_name?: string;
  asn_tags?: string[];
}

export interface NetToolsTracerouteResult {
  target: string;
  resolved_ip?: string;
  protocol: string;
  hop_count: number;
  reached: boolean;
  total_rtt_ms: number;
  hops: NetToolsTracerouteHop[];
  error?: string;
}

export interface NetToolsDNSQueryPayload {
  domain: string;
  record_type: string;
  resolver?: string;
  ecs_subnet?: string;
  timeout_ms?: number;
  node_ids?: string[];
}

export interface NetToolsDNSRecord {
  name: string;
  record_type: string;
  ttl: number;
  value: string;
  country_iso?: string;
  city_name?: string;
  asn?: number;
  asn_name?: string;
  asn_tags?: string[];
}

export interface NetToolsDirectDNSResult {
  domain: string;
  record_type: string;
  resolver: string;
  ecs_subnet?: string;
  rcode: string;
  authoritative: boolean;
  truncated: boolean;
  used_tcp: boolean;
  latency_ms: number;
  records: NetToolsDNSRecord[];
}

export interface NetToolsEdgeDNSResult {
  domain: string;
  record_type: string;
  resolver: string;
  rcode: string;
  authoritative: boolean;
  truncated: boolean;
  used_tcp: boolean;
  latency_ms: number;
  records: NetToolsDNSRecord[];
  error?: string;
}

export interface NetToolsProbeNodeResult {
  node_id: string;
  node_name: string;
  node_geo: string;
  node_asn: number;
  status: NetToolsNodeResultStatus;
  ping?: NetToolsPingBatchResult;
  traceroute?: NetToolsTracerouteResult;
  dns?: NetToolsEdgeDNSResult;
  compute?: ComputeConnectivitySample[];
  error?: string;
  finished_at?: string;
}

export type TopologyNodeKind = 'controller' | 'edge' | 'compute' | 'connector';

export type TopologyComputeAccess =
  | 'verified_unix'
  | 'verified_edge_ingress'
  | 'candidate'
  | 'no_candidate_paths'
  | 'connection_failed'
  | 'auth_failed'
  | 'executor_not_ready';

export interface TopologyNode {
  id: string;
  ref_id: number;
  node_id?: string;
  kind: TopologyNodeKind;
  name: string;
  region?: string;
  group?: string;
  tags?: Pick<NodeTagSummary, 'tag_id' | 'kind' | 'name'>[];
  status: string;
  last_seen_at?: string;
  address?: string;
  port?: number;
  access?: TopologyComputeAccess | string;
  diagnostic_code?: string;
}

export interface TopologyLink {
  id: string;
  source: string;
  target: string;
  protocol: string;
  status: 'connected' | 'candidate' | 'stale' | 'failed';
  rtt_ms?: number;
  observed_at?: string;
  tunnel_id?: number;
  via?: string;
  diagnostic_code?: string;
  detail?: string;
}

export interface NetworkTopologySnapshot {
  captured_at: string;
  nodes: TopologyNode[];
  links: TopologyLink[];
}

export interface ComputeConnectivitySample {
  path_kind?: string;
  outcome: string;
  diagnostic_code?: string;
  detail?: string;
  rtt_ms?: number;
  http_code?: number;
}

export interface NetToolsProbeTaskState {
  task_id: string;
  kind: 'ping_batch' | 'traceroute' | 'dns_query' | 'compute_connectivity';
  target: string;
  created_at: string;
  expires_at: string;
  total_nodes: number;
  completed_nodes: number;
  status: NetToolsTaskStatus;
  nodes: NetToolsProbeNodeResult[];
}

export interface NetToolsDNSQueryResponse {
  mode: 'direct' | 'nodes';
  direct_result?: NetToolsDirectDNSResult;
  task?: NetToolsProbeTaskState;
}

export interface NetToolsTracerouteHistoryItem {
  id: number;
  task_id: string;
  trigger_type: 'manual' | 'auto';
  node_id: string;
  target: string;
  resolved_ip: string;
  target_asn: number;
  target_country: string;
  protocol: string;
  hop_count: number;
  reached: boolean;
  total_rtt_ms: number;
  hops: NetToolsTracerouteHop[];
  as_path: number[];
  error_message?: string;
  created_at: string;
}

export interface NetToolsTracerouteHistoryQuery {
  p?: number;
  page_size?: number;
  node_id?: string;
  target?: string;
  trigger_type?: string;
  target_asn?: number;
}

export interface NetToolsTracerouteHistoryPage {
  total: number;
  results: NetToolsTracerouteHistoryItem[];
}

export interface NetToolsIPLookupResult {
  ip: string;
  continent_code?: string;
  country_iso: string;
  country_name: string;
  region_code?: string;
  city_name: string;
  latitude?: number | null;
  longitude?: number | null;
  accuracy_radius_km?: number;
  geo_source?: string;
  anycast_status?: string;
  asn: number;
  asn_name: string;
  asn_class: string;
  asn_country: string;
  asn_tags: string[];
  prefix: string;
  prefix_hits: number;
  data_sources: string[];
}

export interface NetToolsASNInfo {
  asn: number;
  name: string;
  class: string;
  country: string;
  tags: string[];
  ipv4_prefixes: number;
  ipv6_prefixes: number;
  neighbor_count: number;
}

export interface NetToolsASNeighbor {
  peer_asn: number;
  peer_name: string;
  peer_country: string;
  peer_class: string;
  relation: string;
  tags?: string[];
  observed_rtt_ms?: number;
  sample_count?: number;
}

export interface NetToolsIPLookupResponse {
  query: string;
  resolved_ips: string[];
  primary?: NetToolsIPLookupResult;
  all_results?: NetToolsIPLookupResult[];
  asn_info?: NetToolsASNInfo;
  neighbors: NetToolsASNeighbor[];
  attribution: string;
}

export interface NetToolsASNDetailResponse {
  asn_info: NetToolsASNInfo;
  neighbors: NetToolsASNeighbor[];
  attribution: string;
}

export interface NetToolsPrefixRecord {
  cidr: string;
  asn: number;
  hits: number;
  family: 'ipv4' | 'ipv6';
}

export interface NetToolsASNPrefixesResponse {
  asn: number;
  total: number;
  results: NetToolsPrefixRecord[];
  attribution: string;
}

export interface NetToolsASPathInput {
  target_asn?: number;
  target_ip?: string;
  target_country?: string;
  target_region?: string;
  ip_family?: string;
  node_ids?: string[];
}

export interface NetToolsASPathHopNode {
  asn: number;
  name: string;
  country: string;
  tags?: string[];
}

export interface NetToolsNodeASPathComparison {
  node_id: string;
  node_name: string;
  node_ip: string;
  node_geo: string;
  node_asn: number;
  node_asn_name: string;
  geo_source?: string;
  as_hops: number;
  path: NetToolsASPathHopNode[];
  effective_rtt_ms: number;
  rtt_p95_ms?: number;
  candidate_dispersion_ms?: number;
  prediction_error_ms?: number | null;
  quality_score: number;
  confidence: number;
  measurement_source?: string;
  prediction_method?: string;
  geo_base_rtt_ms?: number;
  geo_base_known?: boolean;
  sample_count?: number;
  distinct_prefixes?: number;
  last_observed_at?: string | null;
  anycast_isolated?: boolean;
  data_source: string;
}

export interface NetToolsASPathResponse {
  target_asn: number;
  target_asn_info?: NetToolsASNInfo;
  target_country?: string;
  target_region?: string;
  ip_family?: string;
  nodes: NetToolsNodeASPathComparison[];
  attribution: string;
}

export interface NetToolsQualityPredictInput {
  target_ip?: string;
  target_asn?: number;
  target_country?: string;
  target_region?: string;
  ip_family?: string;
  node_ids?: string[];
}

export interface NetToolsNodeQualityPrediction {
  node_id: string;
  node_name: string;
  node_ip: string;
  node_geo: string;
  node_asn: number;
  node_asn_name: string;
  geo_source?: string;
  effective_rtt_ms: number;
  rtt_p95_ms: number;
  candidate_dispersion_ms: number;
  prediction_error_ms?: number | null;
  quality_score: number;
  confidence: number;
  measurement_source: string;
  prediction_method: string;
  geo_base_rtt_ms: number;
  geo_base_known?: boolean;
  sample_count: number;
  distinct_prefixes: number;
  last_observed_at?: string | null;
  anycast_isolated?: boolean;
  data_source: string;
}

export interface NetToolsQualityPredictResponse {
  target_ip?: string;
  target_asn: number;
  target_asn_info?: NetToolsASNInfo;
  target_country?: string;
  target_region?: string;
  ip_family: string;
  anycast_status?: string;
  geo_source?: string;
  nodes: NetToolsNodeQualityPrediction[];
  attribution: string;
}

export interface NetToolsQualityMatrixItem {
  id: number;
  node_id: string;
  node_asn: number;
  node_name: string;
  node_geo: string;
  node_status: string;
  node_geo_source?: string;
  client_asn: number;
  client_country: string;
  client_region?: string;
  ip_family?: string;
  aggregation_level?: string;
  stats_version?: number;
  client_asn_name: string;
  tcp_rtt_p50_ms: number;
  tcp_rtt_p95_ms: number;
  tcp_min_rtt_ms: number;
  tcp_retrans_rate: number;
  tcp_sample_count: number;
  tcp_last_seen_at?: string | null;
  probe_rtt_p50_ms?: number;
  probe_loss_rate?: number;
  probe_sample_count?: number;
  probe_proto?: string;
  probe_last_seen_at?: string | null;
  trace_rtt_p50_ms: number;
  trace_loss_rate: number;
  trace_hop_count: number;
  trace_as_path: string;
  trace_sample_count: number;
  trace_last_seen_at?: string | null;
  effective_rtt_ms: number;
  observed_rtt_ms?: number;
  predicted_rtt_ms: number;
  short_rtt_p50_ms?: number;
  short_rtt_p95_ms?: number;
  short_sample_count?: number;
  rtt_ewma_ms?: number;
  distinct_prefix_count?: number;
  geo_base_rtt_ms?: number;
  geo_accuracy_km?: number;
  geo_source?: string;
  geo_confidence?: number;
  measurement_source?: string;
  quality_score: number;
  confidence: number;
  quality_state?: 'healthy' | 'degraded' | 'recovering' | 'stale' | string;
  consecutive_good_windows?: number;
  explore_priority?: number;
  data_source: 'measured' | 'predicted' | string;
  last_observed_at?: string | null;
  updated_at: string;
}

export interface NetToolsQualityMatrixQuery {
  p?: number;
  page_size?: number;
  node_id?: string;
  client_asn?: number;
  client_country?: string;
  client_region?: string;
  ip_family?: string;
  aggregation_level?: string;
  measurement_source?: string;
  data_source?: string;
  search?: string;
  sort_by?: string;
  sort_order?: 'asc' | 'desc';
}

export interface NetToolsQualityMatrixPage {
  total: number;
  results: NetToolsQualityMatrixItem[];
}

export interface NetToolsProbeTargetNodeState {
  id: number;
  node_id: string;
  node_name: string;
  node_geo: string;
  node_status: string;
  target_id: number;
  consecutive_failures: number;
  last_probed_at?: string | null;
  last_success_at?: string | null;
  next_probe_at?: string | null;
  last_error: string;
  last_rtt_ms: number;
  updated_at: string;
}

export interface NetToolsProbeTarget {
  id: number;
  name: string;
  ip: string;
  ip_family: string;
  probe_proto: 'icmp' | 'tcp' | 'traceroute' | string;
  port: number;
  asn: number;
  country: string;
  region: string;
  target_type: 'public_anchor' | 'customer_isp' | 'manual' | string;
  anycast_status: 'unknown' | 'unicast' | 'confirmed' | string;
  enabled: boolean;
  notes: string;
  created_at: string;
  updated_at: string;
  states: NetToolsProbeTargetNodeState[];
}

export interface NetToolsProbeTargetPage {
  total: number;
  results: NetToolsProbeTarget[];
}

export interface NetToolsProbeTargetQuery {
  p?: number;
  page_size?: number;
  asn?: number;
  country?: string;
  ip_family?: string;
  target_type?: string;
  anycast_status?: string;
  enabled?: boolean;
  search?: string;
}

export interface NetToolsProbeTargetInput {
  name?: string;
  ip: string;
  probe_proto?: 'icmp' | 'tcp' | 'traceroute' | string;
  port?: number;
  asn?: number;
  country?: string;
  region?: string;
  target_type?: 'public_anchor' | 'customer_isp' | 'manual' | string;
  anycast_status?: 'unknown' | 'unicast' | 'confirmed' | string;
  enabled?: boolean;
  notes?: string;
}

export interface NetToolsProbeTargetUpdateInput {
  name?: string;
  probe_proto?: 'icmp' | 'tcp' | 'traceroute' | string;
  port?: number;
  asn?: number;
  country?: string;
  region?: string;
  target_type?: 'public_anchor' | 'customer_isp' | 'manual' | string;
  anycast_status?: 'unknown' | 'unicast' | 'confirmed' | string;
  enabled?: boolean;
  notes?: string;
}

export interface NetToolsDatasetStatus {
  key: string;
  filename: string;
  loaded: boolean;
  path: string;
  size_bytes: number;
  record_count: number;
  updated_at?: string | null;
  source_url: string;
  license: string;
  error?: string;
}

export interface NetToolsNetIntelStatusResponse {
  data_dir: string;
  datasets: NetToolsDatasetStatus[];
  caida_enabled: boolean;
  auto_probe_enabled: boolean;
  attribution: string;
}

export interface NetToolsTriggerSyncResponse {
  task_id?: string;
  mode: 'queued' | 'inline';
  summary?: {
    data_dir: string;
    geoip_source: string;
    caida_enabled: boolean;
    updated_files: string[];
    skipped_files?: string[];
    errors?: Record<string, string>;
    backfilled_nodes: number;
    duration_ms: number;
  };
}

export interface NetToolsASUpstreamNode {
  asn: number;
  name: string;
  short_name: string;
  country: string;
  class: string;
  tags?: string[];
  role: 'origin' | 'transit' | 'tier1_upstream' | 'tier1';
  layer: number;
  is_tier1: boolean;
  path_hits: number;
}

export interface NetToolsASUpstreamEdge {
  from: number;
  to: number;
  kind: 'upstream' | 'tier1_interconnect' | 'observed';
  path_hits: number;
  observed_rtt_ms?: number;
  sample_count?: number;
}

export interface NetToolsASNUpstreamGraphResponse {
  origin_asn: number;
  sampled_prefix?: string;
  data_source:
    | 'caida'
    | 'ripestat_lg'
    | 'ripestat_neighbours'
    | 'observed'
    | 'none';
  attribution: string;
  total_paths_parsed: number;
  nodes: NetToolsASUpstreamNode[];
  edges: NetToolsASUpstreamEdge[];
  cached: boolean;
  generated_at: string;
}

export type NodeTagColor =
  | 'slate'
  | 'gray'
  | 'zinc'
  | 'neutral'
  | 'stone'
  | 'red'
  | 'orange'
  | 'amber'
  | 'yellow'
  | 'lime'
  | 'green'
  | 'emerald'
  | 'teal'
  | 'cyan'
  | 'sky'
  | 'blue'
  | 'indigo'
  | 'violet'
  | 'purple'
  | 'fuchsia'
  | 'pink'
  | 'rose';

export interface NodeTagSummary {
  tag_id: number;
  kind: NodeTagKind;
  slug: string;
  name: string;
  color: string;
  default_weight: number;
  weight_override?: number | null;
  effective_weight: number;
}

export interface NodeTagBindingInput {
  tag_id: number;
  weight_override?: number | null;
}

export type NodeTagKind = 'ordinary' | 'region';

export interface NodeTagItem {
  id: number;
  kind: NodeTagKind;
  name: string;
  slug: string;
  color: string;
  description: string;
  default_weight: number;
  created_at: string;
  updated_at: string;
}

export interface NodeTagInput {
  kind: NodeTagKind;
  name: string;
  slug: string;
  color: string;
  description: string;
  default_weight: number | null;
}

export type SmartDNSOverviewWindow = '1h' | '6h' | '24h' | '7d';

export interface SmartDNSOverviewSeriesPoint {
  timestamp: string;
  qps: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
  latency_p99_ms: number;
  cache_hit_ratio: number;
  queries_total: number;
  queries_error: number;
}

export interface SmartDNSOverview {
  enabled: boolean;
  delegation_domain: string;
  total_instances: number;
  online_instances: number;
  total_qps: number;
  avg_p50_ms: number;
  avg_p95_ms: number;
  avg_p99_ms: number;
  avg_cache_hit_ratio: number;
  active_policies: number;
  managed_domains: number;
  snapshot_version: number;
  snapshot_etag: string;
  window: SmartDNSOverviewWindow | string;
  series: SmartDNSOverviewSeriesPoint[];
}

export interface SmartDNSSettings {
  enabled: boolean;
  delegation_domain: string;
  ns_hosts: string[];
  default_ttl: number;
  snapshot_interval_seconds: number;
  update_repo: string;
  discovery_token: string;
}

export interface SmartDNSSettingsInput {
  enabled?: boolean;
  delegation_domain?: string;
  ns_hosts?: string[];
  default_ttl?: number;
  snapshot_interval_seconds?: number;
  update_repo?: string;
}

export interface SmartDNSDelegationVerifyResult {
  delegation_domain: string;
  configured_ns_hosts: string[];
  observed_ns_records: string[];
  matched_ns_hosts: string[];
  missing_ns_hosts: string[];
  verified: boolean;
  checked_at: string;
  error?: string;
}

export interface SmartDNSDelegationApplyResult {
  provider: DnsProvider;
  zone: string;
  created: number;
  removed: number;
}

export type SmartDNSUpdateChannel = 'stable' | 'canary';
export type SmartDNSUpdateStatus =
  | ''
  | 'queued'
  | 'running'
  | 'succeeded'
  | 'failed'
  | 'timed_out';

export interface SmartDNSDiscoveryToken {
  discovery_token: string;
}

export interface SmartDNSInstance {
  id: number;
  instance_id: string;
  name: string;
  mode: string;
  public_addr: string;
  listen_addr: string;
  geo_name: string;
  geo_latitude?: number | null;
  geo_longitude?: number | null;
  version: string;
  status: string;
  connected: boolean;
  snapshot_version: number;
  snapshot_etag: string;
  qps: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  success_total: number;
  error_total: number;
  cache_hit_ratio: number;
  cpu_usage_percent: number;
  memory_usage_percent: number;
  remote_update_supported?: boolean;
  update_channel?: SmartDNSUpdateChannel | '';
  update_status?: SmartDNSUpdateStatus;
  update_requested_at?: string | null;
  last_seen_at?: string | null;
  last_error: string;
  quarantined_at?: string | null;
  quarantine_reason: string;
  access_token?: string;
  install_command?: string;
  created_at: string;
  updated_at: string;
}

export interface SmartDNSInstanceInput {
  name: string;
  public_addr: string;
  listen_addr: string;
  geo_name: string;
  geo_latitude?: number | null;
  geo_longitude?: number | null;
}

export interface SmartDNSQuarantineInput {
  reason: string;
}

export interface SmartDNSPolicyWeights {
  latency: number;
  load: number;
  geo: number;
}

export interface SmartDNSPolicyFilters {
  node_ids: string[];
  countries: string[];
  tags: string[];
  exclude?: Omit<SmartDNSPolicyFilters, 'exclude'>;
}

export interface SmartDNSFlowPredicate {
  field:
    | 'area'
    | 'country'
    | 'continent'
    | 'region'
    | 'qtype'
    | 'ip'
    | 'asn'
    | 'asn_name'
    | 'time';
  operator?: 'contains' | 'regex';
  values?: string[];
  start?: string;
  end?: string;
  time_zone?: string;
}

export interface SmartDNSAnswerPool {
  filters: SmartDNSPolicyFilters;
  max_answers?: number;
  ttl?: number;
  overflow?: boolean;
}

export interface SmartDNSFlowSwitchCase {
  id: string;
  label: string;
  condition: string;
  match?: SmartDNSFlowPredicate[];
}

export interface SmartDNSFlowNodeData {
  target_cname?: string;
  hit_policy?: string;
  cases?: SmartDNSFlowSwitchCase[];
  mode?: string;
  weights?: SmartDNSPolicyWeights;
  use_tag_weights?: boolean;
  filters?: SmartDNSPolicyFilters;
  max_answers?: number;
  ttl?: number;
  strict_pool?: boolean;
  backup?: SmartDNSAnswerPool;
  no_data?: boolean;
}

export interface SmartDNSFlowNode {
  id: string;
  type: 'input' | 'condition' | 'action' | 'output' | string;
  label: string;
  position: XYPosition;
  data: SmartDNSFlowNodeData;
}

export interface SmartDNSFlowEdge {
  id: string;
  source: string;
  source_handle?: string;
  target: string;
}

export interface SmartDNSFlowGraph {
  nodes: SmartDNSFlowNode[];
  edges: SmartDNSFlowEdge[];
}

export interface SmartDNSPolicyConfig {
  mode: string;
  weights: SmartDNSPolicyWeights;
  use_tag_weights: boolean;
  filters: SmartDNSPolicyFilters;
  max_answers?: number;
  ttl?: number;
  graph?: SmartDNSFlowGraph | null;
}

export interface SmartDNSPolicy {
  cname_targets?: string[];
  id: number;
  name: string;
  description: string;
  scope_type: 'all' | 'domains' | string;
  scope_domains: string[];
  strategy_type: 'smart' | 'load_balance' | 'custom' | string;
  priority: number;
  ttl: number;
  max_answers: number;
  enabled: boolean;
  is_default: boolean;
  fallback_strategy: string;
  fallback_node_ids: string[];
  config: SmartDNSPolicyConfig;
  jdm_json: string;
  revision: number;
  created_at: string;
  updated_at: string;
}

export interface SmartDNSPolicyInput {
  name: string;
  description: string;
  scope_type: string;
  scope_domains: string[];
  strategy_type: string;
  priority: number;
  ttl: number;
  max_answers: number;
  enabled?: boolean;
  is_default?: boolean;
  fallback_strategy: string;
  fallback_node_ids: string[];
  config: SmartDNSPolicyConfig;
  jdm_json: string;
}

export interface SmartDNSPolicyValidateInput {
  policy_id?: number;
  strategy_type: string;
  config: SmartDNSPolicyConfig;
  jdm_json: string;
}

export interface SmartDNSPolicyValidateResult {
  valid: boolean;
  compiled_jdm: string;
}

export interface SmartDNSSimulateInput {
  at_unix?: number;
  domain: string;
  qtype: 'A' | 'AAAA' | string;
  client_ip: string;
  policy_id?: number;
  has_ecs?: boolean;
}

export interface SmartDNSSimulatorClientContext {
  client_ip: string;
  client_prefix: string;
  ip_family: string;
  asn: number;
  asn_name?: string;
  country_iso: string;
  region_code?: string;
  city_name?: string;
  latitude?: number | null;
  longitude?: number | null;
  geo_accuracy_km: number;
  geo_source: string;
  anycast_status?: string;
}

export interface SmartDNSSelectedAnswer {
  node_id: string;
  name: string;
  ip: string;
  score: number;
}

export interface SmartDNSCandidateTrace {
  node_id: string;
  name: string;
  ip: string;
  eligible: boolean;
  overloaded: boolean;
  selected: boolean;
  exclusion_reason?: string;
  source_tier?: string;
  effective_rtt_ms: number;
  rtt_p95_ms?: number;
  p95_weight?: number;
  loss_rate: number;
  confidence?: number;
  quality_state?: string;
  explore_priority?: number;
  load_index: number;
  latency_score: number;
  load_score: number;
  geo_score: number;
  tag_multiplier: number;
  final_score: number;
}

export interface SmartDNSSelectionResult {
  record_type?: string;
  cname_target?: string;
  rcode?: string;
  policy_id: number;
  policy_name: string;
  mode: string;
  ttl: number;
  fallback_used: boolean;
  fallback_reason?: string;
  hysteresis_applied: boolean;
  exploration_used?: boolean;
  explored_node_id?: string;
  matched_nodes: string[];
  matched_conditions: string[];
  answers: SmartDNSSelectedAnswer[];
  candidates: SmartDNSCandidateTrace[];
}

export interface SmartDNSSimulateResult {
  domain: string;
  qtype: string;
  client: SmartDNSSimulatorClientContext;
  selection: SmartDNSSelectionResult;
}
