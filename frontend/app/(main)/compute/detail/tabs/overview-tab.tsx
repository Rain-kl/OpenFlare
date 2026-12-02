'use client';

import Link from 'next/link';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  NodeService,
  NodeTagService,
  nodeTagQueryKey,
  type NodeItem,
} from '@/lib/services/openflare';
import {
  ComputeService,
  computeDeploymentsKey,
  type ComputeDeployment,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { formatBytes } from '@/lib/utils/metrics';

import { useComputePages } from '../../components/compute-data';
import { useComputeRoutes } from './domains-tab';

type InstanceStatusRow = {
  key: string;
  regionLabel: string;
  targetDeploymentId: number;
  nodeId: number;
  node?: NodeItem;
  servingDeploymentId?: number;
  attempt: number;
  ready: boolean;
  offline: boolean;
};

function nodeRegionId(node: NodeItem): number {
  return node.tags?.find((tag) => tag.kind === 'region')?.id ?? 0;
}

function isReplicaReady(
  deployment: ComputeDeployment,
  nodeId: number,
  regionId: number,
  now: number,
): boolean {
  return Boolean(
    deployment.replicas?.some(
      (replica) =>
        replica.executor_node_id === nodeId &&
        replica.region_id === regionId &&
        replica.serving &&
        replica.ready_until &&
        Date.parse(replica.ready_until) > now,
    ),
  );
}

export function OverviewTab({ project }: { project: ComputeProject }) {
  const t = useTranslations('compute');
  const topology = useTranslations('networkTopology');
  const targets = project.targets ?? [];
  const tags = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
    enabled: targets.length > 0,
  });
  const deploymentsQuery = useComputePages(
    computeDeploymentsKey(project.id),
    (before) => ComputeService.listDeployments(project.id, before),
    targets.length ? 3000 : false,
  );
  const { query: routeQuery, routes } = useComputeRoutes(project.id);
  const nodes = useQuery({
    queryKey: ['openflare', 'compute-executors'],
    queryFn: () => NodeService.listNodes(),
    refetchInterval: targets.length ? 10000 : false,
  });
  const deployments = deploymentsQuery.data?.pages.flat() ?? [];
  const now = Math.max(deploymentsQuery.dataUpdatedAt, 0);
  const detailPath = `/compute/detail?id=${project.id}`;
  const regionName = (regionId: number) =>
    regionId === 0
      ? t('mainRegion')
      : (tags.data?.find((tag) => tag.id === regionId)?.name ?? `#${regionId}`);

  const rows: InstanceStatusRow[] = [];
  for (const target of targets) {
    const label = regionName(target.region_id);
    const targetDeployment = deployments.find(
      (item) => item.id === target.deployment_id,
    );
    const matchedIds = new Set<number>();
    for (const node of nodes.data ?? []) {
      if (
        node.node_type === 'compute_node' &&
        node.status !== 'quarantined' &&
        nodeRegionId(node) === target.region_id
      ) {
        matchedIds.add(node.id);
      }
    }
    for (const deployment of deployments) {
      for (const replica of deployment.replicas ?? []) {
        if (
          replica.region_id === target.region_id &&
          (deployment.id === target.deployment_id ||
            (replica.serving &&
              replica.ready_until &&
              Date.parse(replica.ready_until) > now))
        ) {
          matchedIds.add(replica.executor_node_id);
        }
      }
    }
    for (const nodeId of [...matchedIds].sort((a, b) => a - b)) {
      const node = nodes.data?.find((item) => item.id === nodeId);
      const targetReplica = targetDeployment?.replicas?.find(
        (replica) =>
          replica.executor_node_id === nodeId &&
          replica.region_id === target.region_id,
      );
      const servingDeployment = deployments.find((deployment) =>
        isReplicaReady(deployment, nodeId, target.region_id, now),
      );
      rows.push({
        key: `${target.region_id}:${nodeId}`,
        regionLabel: label,
        targetDeploymentId: target.deployment_id,
        nodeId,
        node,
        servingDeploymentId: servingDeployment?.id,
        attempt: targetReplica?.attempt ?? 0,
        ready: servingDeployment?.id === target.deployment_id,
        offline: node != null && node.status !== 'online',
      });
    }
  }

  return (
    <div className='flex flex-col gap-5'>
      <div className='grid gap-4 rounded-lg border border-dashed p-4 sm:grid-cols-3'>
        <div className='sm:col-span-2'>
          <p className='text-xs text-muted-foreground'>{t('targetVersions')}</p>
          {targets.length ? (
            <dl className='mt-1 space-y-1'>
              {targets.map((target) => (
                <div
                  className='flex items-baseline gap-3'
                  key={target.region_id}
                >
                  <dt className='text-sm'>{regionName(target.region_id)}</dt>
                  <dd className='font-mono font-semibold tabular-nums'>
                    #{target.deployment_id}
                  </dd>
                </div>
              ))}
            </dl>
          ) : (
            <p className='mt-1 text-lg font-semibold'>—</p>
          )}
        </div>
        <div>
          <p className='text-xs text-muted-foreground'>{t('domains')}</p>
          <p className='mt-1 text-lg font-semibold tabular-nums'>
            {routeQuery.isSuccess
              ? routes.reduce(
                  (count, route) => count + route.zone_domains.length,
                  0,
                )
              : '—'}
          </p>
        </div>
      </div>
      <Button asChild className='self-start' size='sm'>
        <Link href={`${detailPath}&tab=deployments`}>
          {t('manageDeployments')}
        </Link>
      </Button>
      {(deploymentsQuery.isError ||
        nodes.isError ||
        routeQuery.isError ||
        tags.isError) && (
        <ErrorInline
          message={t('overviewPartial')}
          onRetry={() => {
            if (targets.length) {
              void deploymentsQuery.refetch();
              void tags.refetch();
            }
            void nodes.refetch();
            void routeQuery.refetch();
          }}
        />
      )}
      {targets.length > 0 && (
        <section className='flex flex-col gap-3'>
          <h2 className='text-sm font-semibold'>{t('executorResources')}</h2>
          {rows.length > 0 ? (
            <DataTableFrame>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('executor')}</TableHead>
                    <TableHead>{t('executionRegion')}</TableHead>
                    <TableHead>{t('version')}</TableHead>
                    <TableHead>{t('state')}</TableHead>
                    <TableHead>{t('cpuMillis')}</TableHead>
                    <TableHead>{t('memoryAvailable')}</TableHead>
                    <TableHead>{t('freeSlots')}</TableHead>
                    <TableHead>{t('coremark')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {rows.map((row) => {
                    const node = row.node;
                    const capacity = node?.compute_capacity;
                    const versionLabel = row.ready
                      ? `#${row.targetDeploymentId}`
                      : row.servingDeploymentId
                        ? `#${row.servingDeploymentId} → #${row.targetDeploymentId}`
                        : `#${row.targetDeploymentId}`;
                    const statusBadge = row.ready
                      ? {
                          tone: 'success' as const,
                          label: topology('versionLoaded'),
                        }
                      : row.offline
                        ? {
                            tone: 'neutral' as const,
                            label: t('offlinePendingSync'),
                          }
                        : row.servingDeploymentId
                          ? {
                              tone: 'warning' as const,
                              label: t('rollingDeployment'),
                            }
                          : row.attempt > 0
                            ? {
                                tone: 'warning' as const,
                                label: t('unavailable'),
                              }
                            : {
                                tone: 'info' as const,
                                label: t('rollingDeployment'),
                              };
                    return (
                      <TableRow key={row.key}>
                        <TableCell className='break-all'>
                          {node?.node_type === 'compute_node' ? (
                            <Link
                              href={`/network-topology?node=compute%3A${node.id}`}
                              className='font-medium text-primary underline-offset-4 hover:underline'
                              title={topology('diagnoseLink')}
                            >
                              {node.name}
                            </Link>
                          ) : (
                            (node?.name ?? `#${row.nodeId}`)
                          )}
                        </TableCell>
                        <TableCell>{row.regionLabel}</TableCell>
                        <TableCell className='font-mono tabular-nums'>
                          {versionLabel}
                        </TableCell>
                        <TableCell>
                          <StatusBadge tone={statusBadge.tone}>
                            {statusBadge.label}
                          </StatusBadge>
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity?.effective_cpu_millis ?? '—'}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity
                            ? formatBytes(capacity.memory_available_bytes)
                            : '—'}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity
                            ? `${capacity.free_invocation_slots} / ${capacity.invocation_slots}`
                            : '—'}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity?.benchmark
                            ? Math.round(
                                capacity.benchmark.iterations_per_second,
                              ).toLocaleString()
                            : '—'}
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </DataTableFrame>
          ) : (
            !nodes.isLoading && (
              <EmptyStateWithBorder description={t('noExecutors')} />
            )
          )}
        </section>
      )}
    </div>
  );
}
