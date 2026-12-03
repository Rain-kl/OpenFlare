import type { NodeItem, ProxyRouteItem } from '@/lib/services/openflare';
import type {
  ComputeDeployment,
  ComputeMetricBucket,
  ComputeProject,
  ComputeTarget,
} from '@/lib/services/openflare/compute';

import { isExecutorInRegion } from '../../components/compute-data';

export interface ComputeInstanceStatusRow {
  nodeId: number;
  node?: NodeItem;
  servingDeploymentId?: number;
  ready: boolean;
  offline: boolean;
  unavailable: boolean;
}

export interface ComputeRegionSnapshot {
  target: ComputeTarget;
  rows: ComputeInstanceStatusRow[];
  ready: number;
  total: number;
  hasTarget: boolean;
  deployment?: ComputeDeployment;
}

export interface ComputeBoundEndpoint {
  routeId: number;
  siteName: string;
  domainId: number;
  domain: string;
  https: boolean;
  enabled: boolean;
  regionId: number;
  wildcard: boolean;
  routable: boolean;
  url?: string;
}

export interface ComputeMetricSummary {
  calls: number;
  errors: number;
  cancelled: number;
  cpuMicros: number;
  elapsedMicros: number;
  errorRate: number;
  meanCpuMs: number;
  meanElapsedMs: number;
}

export function normalizeComputeMetricBuckets(
  reported: ComputeMetricBucket[] | undefined,
  hours: number,
): ComputeMetricBucket[] {
  if (!reported?.length) return [];
  const interval = hours === 1 ? 300 : 3600;
  const first = reported[0].bucket_epoch;
  const last = reported.at(-1)!.bucket_epoch;
  const byEpoch = new Map(reported.map((row) => [row.bucket_epoch, row]));
  const length = Math.max(1, Math.round((last - first) / interval) + 1);
  return Array.from({ length }, (_, index) => {
    const epoch = first + interval * index;
    return (
      byEpoch.get(epoch) ?? {
        bucket_epoch: epoch,
        executions: 0,
        failures: 0,
        cancelled: 0,
        cpu_micros: 0,
        elapsed_micros: 0,
      }
    );
  });
}

export function summarizeComputeMetricBuckets(
  rows: ComputeMetricBucket[],
): ComputeMetricSummary {
  const totals = rows.reduce(
    (acc, row) => ({
      calls: acc.calls + row.executions,
      errors: acc.errors + row.failures,
      cancelled: acc.cancelled + row.cancelled,
      cpuMicros: acc.cpuMicros + row.cpu_micros,
      elapsedMicros: acc.elapsedMicros + row.elapsed_micros,
    }),
    { calls: 0, errors: 0, cancelled: 0, cpuMicros: 0, elapsedMicros: 0 },
  );
  const divisor = totals.calls || 1;
  return {
    ...totals,
    errorRate: totals.calls > 0 ? (totals.errors / totals.calls) * 100 : 0,
    meanCpuMs: totals.cpuMicros / (1000 * divisor),
    meanElapsedMs: totals.elapsedMicros / (1000 * divisor),
  };
}

export function buildComputeRegionSnapshots({
  project,
  deployments,
  nodes,
  nodesLoaded,
  now,
}: {
  project: ComputeProject;
  deployments: ComputeDeployment[];
  nodes: NodeItem[] | undefined;
  nodesLoaded: boolean;
  now: number;
}): ComputeRegionSnapshot[] {
  const targets = project.targets ?? [];
  const nodesById = new Map((nodes ?? []).map((node) => [node.id, node]));
  const deploymentsById = new Map(deployments.map((item) => [item.id, item]));

  return targets.map((target) => {
    const fixed = target.executor_nodes?.map(({ node_id }) => node_id) ?? [];
    const matchedIds = new Set(fixed);
    const servingVersions = new Map<number, number>();

    for (const node of nodesById.values()) {
      if (
        !fixed.length &&
        isExecutorInRegion(node, project.owner_user_id, target.region_id)
      ) {
        matchedIds.add(node.id);
      }
    }

    for (const deployment of deployments) {
      const isTarget = deployment.id === target.deployment_id;
      for (const replica of deployment.replicas ?? []) {
        if (replica.region_id !== target.region_id) continue;
        if (fixed.length && !matchedIds.has(replica.executor_node_id)) continue;
        const serving =
          !project.stopped &&
          replica.serving &&
          replica.ready_until &&
          Date.parse(replica.ready_until) > now;
        if (isTarget || serving) {
          matchedIds.add(replica.executor_node_id);
        }
        if (
          serving &&
          (isTarget || !servingVersions.has(replica.executor_node_id))
        ) {
          servingVersions.set(replica.executor_node_id, deployment.id);
        }
      }
    }

    const rows: ComputeInstanceStatusRow[] = [...matchedIds]
      .sort((left, right) => left - right)
      .map((nodeId) => {
        const node = nodesById.get(nodeId);
        const servingDeploymentId = servingVersions.get(nodeId);
        return {
          nodeId,
          node,
          servingDeploymentId,
          ready: servingDeploymentId === target.deployment_id,
          offline: node != null && node.status !== 'online',
          unavailable: Boolean(
            fixed.length &&
              nodesLoaded &&
              (!node ||
                !isExecutorInRegion(
                  node,
                  project.owner_user_id,
                  target.region_id,
                )),
          ),
        };
      });

    const deployment = deploymentsById.get(target.deployment_id);
    return {
      target,
      rows,
      ready: rows.filter((row) => row.ready).length,
      total: rows.length,
      hasTarget: deployment != null,
      deployment,
    };
  });
}

export function extractComputeBoundEndpoints(
  project: ComputeProject,
  routes: ProxyRouteItem[],
): ComputeBoundEndpoint[] {
  const targetRegionIds = new Set(
    (project.targets ?? []).map((target) => target.region_id),
  );
  const endpoints: ComputeBoundEndpoint[] = [];

  for (const route of routes) {
    const regionId = route.compute_region_id ?? 0;
    const regionActive = targetRegionIds.has(regionId);
    for (const domain of route.zone_domains) {
      const wildcard = domain.domain.startsWith('*.');
      const routable =
        route.enabled && regionActive && !wildcard && !project.stopped;
      endpoints.push({
        routeId: route.id,
        siteName: route.site_name,
        domainId: domain.id,
        domain: domain.domain,
        https: route.enable_https,
        enabled: route.enabled,
        regionId,
        wildcard,
        routable,
        url: wildcard
          ? undefined
          : `${route.enable_https ? 'https' : 'http'}://${domain.domain}`,
      });
    }
  }

  return endpoints;
}

export function resolveComputeLiveState({
  project,
  regions,
  loading,
}: {
  project: ComputeProject;
  regions: ComputeRegionSnapshot[];
  loading: boolean;
}): {
  key:
    | 'stopped'
    | 'unpublished'
    | 'healthy'
    | 'rolling'
    | 'degraded'
    | 'deploymentConfigured';
  tone: 'neutral' | 'success' | 'warning' | 'info';
  dot: boolean;
} {
  if (project.stopped) {
    return { key: 'stopped', tone: 'neutral', dot: true };
  }
  const targets = project.targets ?? [];
  if (!targets.length) {
    return { key: 'unpublished', tone: 'neutral', dot: false };
  }
  if (loading) {
    return { key: 'deploymentConfigured', tone: 'info', dot: false };
  }
  const total = regions.reduce((sum, region) => sum + region.total, 0);
  const ready = regions.reduce((sum, region) => sum + region.ready, 0);
  const allTargetsResolved = regions.every((region) => region.hasTarget);
  if (!allTargetsResolved) {
    return { key: 'deploymentConfigured', tone: 'info', dot: false };
  }
  if (total === 0) {
    return { key: 'degraded', tone: 'warning', dot: true };
  }
  if (ready === total) {
    return { key: 'healthy', tone: 'success', dot: true };
  }
  if (ready > 0) {
    return { key: 'rolling', tone: 'warning', dot: true };
  }
  const hasOfflineOnly = regions.every((region) =>
    region.rows.every((row) => row.offline || row.unavailable),
  );
  return hasOfflineOnly
    ? { key: 'degraded', tone: 'warning', dot: true }
    : { key: 'rolling', tone: 'info', dot: true };
}
