import type { StatusTone } from '@/components/common';
import type {
  NodeFleetHealthState,
  NodeFleetRange,
  NodeFleetRow,
  NodeFleetThresholds,
} from '@/lib/services/openflare';

export type FleetFilterKey = 'all' | 'anomaly' | 'resource' | 'offline';
export type FleetSortKey =
  | 'severity'
  | 'uptime'
  | 'success'
  | 'rps'
  | 'latency'
  | 'memory';

export const FLEET_RANGES: readonly NodeFleetRange[] = [
  '1h',
  '6h',
  '24h',
  '7d',
  '30d',
];

export function fleetRangeToHours(range: NodeFleetRange): number {
  switch (range) {
    case '1h':
      return 1;
    case '6h':
      return 6;
    case '7d':
      return 168;
    case '30d':
      return 720;
    default:
      return 24;
  }
}

export function buildNodeAccessLogsHref(
  nodeId: string,
  range: NodeFleetRange,
  options?: {
    generatedAt?: string;
    statusClass?: '1xx' | '2xx' | '3xx' | '4xx' | '5xx';
  },
): string {
  const params = new URLSearchParams({ node_id: nodeId });
  if (options?.statusClass) {
    params.set('status_class', options.statusClass);
  }
  const parsed = options?.generatedAt
    ? Date.parse(options.generatedAt)
    : Number.NaN;
  if (Number.isFinite(parsed)) {
    const until = new Date(parsed);
    const since = new Date(
      until.getTime() - fleetRangeToHours(range) * 3_600_000,
    );
    params.set('since', since.toISOString());
    params.set('until', until.toISOString());
  }
  return `/access-logs?${params.toString()}`;
}

export function formatNumber(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—';
  return Math.round(value).toLocaleString();
}

export function formatCompact(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—';
  if (value >= 10_000) return `${(value / 1_000).toFixed(1)}k`;
  if (value >= 100) return Math.round(value).toLocaleString();
  return value.toFixed(value >= 10 ? 1 : 2).replace(/\.00$/, '');
}

export function formatPercentValue(
  value: number | null | undefined,
  digits = 2,
): string {
  if (value == null || !Number.isFinite(value)) return '—';
  return `${value.toFixed(digits)}%`;
}

export function formatLatencyMs(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—';
  return `${value.toFixed(1)} ms`;
}

export function formatBucketTick(iso: string, range: NodeFleetRange): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  if (range === '1h' || range === '6h' || range === '24h') {
    return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
  }
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

export function getFleetHealthTone(state: NodeFleetHealthState): StatusTone {
  switch (state) {
    case 'healthy':
      return 'success';
    case 'warning':
    case 'pending':
      return 'warning';
    case 'critical':
    case 'offline':
      return 'destructive';
    case 'quarantined':
      return 'info';
  }
}

const requestColors = {
  healthy: { text: 'text-success', bar: 'h-2 bg-success/80' },
  warning: { text: 'text-warning', bar: 'h-2.5 bg-warning' },
  critical: { text: 'text-destructive', bar: 'h-3 bg-destructive' },
};

export function requestHealthColors(
  success: number,
  thresholds: NodeFleetThresholds,
) {
  if (success < (thresholds.success_rate_critical_pct ?? 99))
    return requestColors.critical;
  if (success < thresholds.success_rate_slo_pct) return requestColors.warning;
  return requestColors.healthy;
}

export function isResourceAlertNode(
  node: NodeFleetRow,
  warnThreshold: number,
): boolean {
  return (
    (node.cpu_usage_percent != null &&
      node.cpu_usage_percent >= warnThreshold) ||
    (node.memory_usage_percent != null &&
      node.memory_usage_percent >= warnThreshold) ||
    (node.storage_usage_percent != null &&
      node.storage_usage_percent >= warnThreshold)
  );
}

export function isAnomalyNode(node: NodeFleetRow): boolean {
  return (
    node.health_state === 'critical' ||
    node.health_state === 'warning' ||
    node.health_state === 'offline'
  );
}

function healthRank(state: NodeFleetHealthState): number {
  switch (state) {
    case 'offline':
      return 5;
    case 'critical':
      return 4;
    case 'warning':
      return 3;
    case 'quarantined':
      return 2;
    case 'pending':
      return 1;
    default:
      return 0;
  }
}

export function filterAndSortFleetNodes(
  nodes: NodeFleetRow[],
  options: {
    filter: FleetFilterKey;
    search: string;
    sortKey: FleetSortKey;
    sortDir: 'asc' | 'desc';
    warnThreshold: number;
  },
): NodeFleetRow[] {
  let list = nodes;
  if (options.filter === 'anomaly') {
    list = list.filter(isAnomalyNode);
  } else if (options.filter === 'resource') {
    list = list.filter((n) => isResourceAlertNode(n, options.warnThreshold));
  } else if (options.filter === 'offline') {
    list = list.filter(
      (n) => n.status === 'offline' || n.status === 'quarantined',
    );
  }

  const query = options.search.trim().toLowerCase();
  if (query) {
    list = list.filter(
      (n) =>
        n.name.toLowerCase().includes(query) ||
        n.node_id.toLowerCase().includes(query) ||
        n.ip.toLowerCase().includes(query) ||
        n.geo_name.toLowerCase().includes(query),
    );
  }

  const dir = options.sortDir === 'asc' ? 1 : -1;
  return [...list].sort((a, b) => {
    switch (options.sortKey) {
      case 'uptime':
        return ((a.uptime_percent ?? -1) - (b.uptime_percent ?? -1)) * dir;
      case 'success':
        return (
          ((a.success_rate_percent ?? -1) - (b.success_rate_percent ?? -1)) *
          dir
        );
      case 'rps':
        return (a.current_rps - b.current_rps) * dir;
      case 'latency':
        return (
          ((a.avg_tcp_rtt_ms ??
            a.avg_origin_tcp_rtt_ms ??
            Number.MAX_SAFE_INTEGER) -
            (b.avg_tcp_rtt_ms ??
              b.avg_origin_tcp_rtt_ms ??
              Number.MAX_SAFE_INTEGER)) *
          dir
        );
      case 'memory':
        return (
          ((a.memory_usage_percent ?? -1) - (b.memory_usage_percent ?? -1)) *
          dir
        );
      default: {
        const diff =
          (healthRank(a.health_state) - healthRank(b.health_state)) * dir;
        if (diff !== 0) return diff;
        if (a.active_alert_count !== b.active_alert_count) {
          return b.active_alert_count - a.active_alert_count;
        }
        return b.current_rps - a.current_rps;
      }
    }
  });
}

export function buildSparklinePolyline(
  values: Array<number | null | undefined>,
  width = 100,
  height = 22,
): { line: string; area: string } | null {
  const clean = values.map((v) => (v != null && Number.isFinite(v) ? v : 0));
  if (clean.length < 2) return null;
  const min = Math.min(...clean);
  const max = Math.max(...clean);
  const span = max - min || 1;
  const points = clean.map((v, i) => {
    const x = (i / (clean.length - 1)) * width;
    const y = height - 2 - ((v - min) / span) * (height - 4);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  return {
    line: points.join(' '),
    area: `0,${height} ${points.join(' ')} ${width},${height}`,
  };
}
