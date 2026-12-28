import {
  type InstallChannel,
  quoteShellArgument,
} from '@/lib/openflare/edge-install';
import { getFormattingLocale } from '@/i18n/format';
import { computeInstancesPath } from '@/lib/navigation/openflare-nav';
import type {
  ApplyResult,
  EdgeStatus,
  NodeHealthEvent,
  NodeItem,
  NodeStatus,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

export { getErrorMessage };

export const WS_CONNECTED_LAST_SEEN = '__OPENFLARE_WS_CONNECTED__';

export type StatusTone = 'success' | 'warning' | 'danger' | 'info';

export type NodeMessageT = (
  key: string,
  values?: Record<string, string | number | Date>,
) => string;

export function isWSConnectedLastSeen(value: string | null | undefined) {
  return value === WS_CONNECTED_LAST_SEEN;
}

export function isMeaningfulTime(
  value: string | null | undefined,
): value is string {
  return (
    Boolean(value) &&
    !isWSConnectedLastSeen(value) &&
    !String(value).startsWith('0001-01-01')
  );
}

export function formatRelativeTime(value: string, t: NodeMessageT) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }

  const diffMs = Date.now() - date.getTime();
  const diffMinutes = Math.floor(diffMs / 60_000);
  if (diffMinutes < 1) return t('relative.justNow');
  if (diffMinutes < 60) return t('relative.minutesAgo', { count: diffMinutes });

  const diffHours = Math.floor(diffMinutes / 60);
  if (diffHours < 24) return t('relative.hoursAgo', { count: diffHours });

  const diffDays = Math.floor(diffHours / 24);
  if (diffDays < 30) return t('relative.daysAgo', { count: diffDays });

  return t('relative.monthsAgo', { count: Math.floor(diffDays / 30) });
}

export function getNodeStatusTone(status: NodeStatus): StatusTone {
  if (status === 'online') return 'success';
  if (status === 'pending') return 'warning';
  return 'danger';
}

export function getNodeStatusLabel(status: NodeStatus, t: NodeMessageT) {
  if (status === 'online') return t('status.online');
  if (status === 'pending') return t('status.pending');
  if (status === 'quarantined') return t('status.quarantined');
  return t('status.offline');
}

export function getApplyTone(result: ApplyResult): StatusTone {
  if (result === 'success') return 'success';
  if (result === 'warning') return 'warning';
  if (result === 'failed') return 'danger';
  return 'warning';
}

export function getApplyLabel(result: ApplyResult, t: NodeMessageT) {
  if (result === 'success') return t('apply.success');
  if (result === 'warning') return t('apply.warning');
  if (result === 'failed') return t('apply.failed');
  return t('apply.none');
}

export function getEdgeStatusTone(status: EdgeStatus): StatusTone {
  if (status === 'healthy') return 'success';
  if (status === 'unhealthy') return 'danger';
  return 'warning';
}

export function getEdgeStatusLabel(status: EdgeStatus, t: NodeMessageT) {
  if (status === 'healthy') return t('health.healthy');
  if (status === 'unhealthy') return t('health.unhealthy');
  return t('health.unknown');
}

export function nodeAddresses(node: NodeItem) {
  if (!node.ipv4 && !node.ipv6)
    return node.ip ? [{ ip: node.ip, locked: node.ip_manual_override }] : [];
  return (['ipv4', 'ipv6'] as const).flatMap((key) => {
    const ip = node[key];
    return ip
      ? [
          {
            ip,
            locked: !!node[key === 'ipv4' ? 'ipv4_override' : 'ipv6_override'],
          },
        ]
      : [];
  });
}

export function getNodeDetailHref(node: Pick<NodeItem, 'id' | 'node_type'>) {
  const base =
    node.node_type === 'compute_node' ? computeInstancesPath : '/nodes';
  return `${base}/detail?id=${node.id}`;
}

export function getServerUrl(value: string) {
  return value.trim().replace(/\/+$/, '');
}

export const defaultOFCPeerListenPort = 19943;
export const defaultTunnelIngressPort = 19944;

export function buildComputeInstallCommand(
  serverUrl: string,
  agentToken: string,
  canary: boolean,
) {
  const steps = [
    'set -e',
    'umask 077',
    'workdir=$(mktemp -d)',
    'trap \'rm -rf -- "$workdir"\' EXIT',
    `printf '%s\\n' ${quoteShellArgument(agentToken)} > "$workdir/node.token"`,
    'curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-compute.sh -o "$workdir/install.sh"',
    `sudo bash "$workdir/install.sh" --install-or-update${canary ? ' canary' : ''} --server-url ${quoteShellArgument(serverUrl)} --token-file "$workdir/node.token"`,
  ];
  return `(${steps.join('; ')})`;
}

export function buildEdgeDockerInstallCommand(
  serverUrl: string,
  agentToken: string,
  channel: InstallChannel = 'stable',
  ofcPeerPort = defaultOFCPeerListenPort,
  tunnelIngressPort = defaultTunnelIngressPort,
) {
  const tag = channel === 'canary' ? 'canary' : 'latest';
  const image = `ghcr.io/rain-kl/openflare-edge:${tag}`;
  return [
    `docker pull ${image} && \\`,
    '(docker rm -f openflare-edge 2>/dev/null || true) && \\',
    'docker run -d --name openflare-edge --restart unless-stopped \\',
    '  --cap-add=NET_RAW \\',
    `  -p ${ofcPeerPort}:${ofcPeerPort}/udp \\`,
    ...(tunnelIngressPort > 0
      ? [`  -p ${tunnelIngressPort}:${tunnelIngressPort}/tcp \\`]
      : []),
    '  -p 80:8080 -p 443:8443 \\',
    '  -v openflare-edge-data:/var/lib/openflare-edge \\',
    `  -e OPENFLARE_EDGE_SERVER_URL=${quoteShellArgument(serverUrl)} \\`,
    '  -e OPENFLARE_EDGE_TOKEN_TYPE=node \\',
    `  -e OPENFLARE_EDGE_TOKEN=${quoteShellArgument(agentToken)} \\`,
    `  ${image}`,
  ].join('\n');
}

export function formatBytes(bytes?: number | null, decimals = 1) {
  if (bytes === undefined || bytes === null || !Number.isFinite(bytes)) {
    return '—';
  }
  if (bytes <= 0) {
    return '0 B';
  }

  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const index = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1,
  );
  const value = bytes / 1024 ** index;
  return `${value.toFixed(decimals)} ${units[index]}`;
}

export function formatPercent(value?: number | null) {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return '—';
  }
  return `${value.toFixed(1)}%`;
}

export function formatMetricCount(value?: number | null) {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return '—';
  }
  return value.toLocaleString(getFormattingLocale());
}

export function formatBytesPerSecond(value?: number | null, windowSeconds = 1) {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return '—';
  }
  if (windowSeconds <= 0) {
    return '—';
  }
  return `${formatBytes(value / windowSeconds)}/s`;
}

export function formatUsageRatio(used?: number | null, total?: number | null) {
  if (used == null || !total || total <= 0) {
    return null;
  }
  return Math.max(0, Math.min(100, (used / total) * 100));
}

export function formatUptime(
  seconds: number | null | undefined,
  t: NodeMessageT,
) {
  if (!seconds || seconds <= 0) {
    return '—';
  }

  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);

  if (days > 0) {
    return t('uptime.daysHours', { days, hours });
  }
  if (hours > 0) {
    return t('uptime.hoursMinutes', { hours, minutes });
  }
  return t('uptime.minutes', { minutes });
}

export function getHealthEventTone(event: {
  status: string;
  severity: string;
}): StatusTone {
  if (event.status === 'resolved') {
    return 'success';
  }
  if (event.severity === 'critical') {
    return 'danger';
  }
  if (event.severity === 'warning') {
    return 'warning';
  }
  return 'info';
}

export function getHealthEventLabel(event: NodeHealthEvent, t: NodeMessageT) {
  switch (event.event_type) {
    case 'update_failed':
      return t('obs.updateFailed');
    case 'update_rolled_back':
      return t('obs.updateRolledBack');
    case 'update_recovery_failed':
      return t('obs.updateRecoveryFailed');
    case 'sync_error':
      return t('obs.syncError');
    default:
      return event.event_type;
  }
}

export function getHealthEventMessage(event: NodeHealthEvent, t: NodeMessageT) {
  const message = event.message || t('obs.noMessage');
  if (!event.event_type.startsWith('update_') || !event.metadata_json) {
    return message;
  }
  try {
    const meta = JSON.parse(event.metadata_json);
    const target = meta?.target_version;
    const running = meta?.running_version;
    if (
      typeof running === 'string' &&
      running &&
      typeof target === 'string' &&
      target
    ) {
      if (event.event_type === 'update_rolled_back') {
        return t('obs.rollbackVersions', { target, running });
      }
      return t('obs.updateVersions', { target, running, message });
    }
  } catch {
    // Legacy or malformed metadata must not hide the original event.
  }
  return message;
}
