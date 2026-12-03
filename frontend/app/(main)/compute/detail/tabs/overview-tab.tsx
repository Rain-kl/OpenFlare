'use client';

import Link from 'next/link';
import { useQueries, useQuery } from '@tanstack/react-query';
import { Settings2 } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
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
  computeDeploymentKey,
  computeDeploymentsKey,
  type ComputeProject,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';
import { formatBytes } from '@/lib/utils/metrics';

import {
  computeExecutorsKey,
  isExecutorInRegion,
  useComputePages,
} from '../../components/compute-data';
import { useComputeRoutes } from './domains-tab';

type InstanceStatusRow = {
  nodeId: number;
  node?: NodeItem;
  servingDeploymentId?: number;
  ready: boolean;
  offline: boolean;
  unavailable: boolean;
};

export function OverviewTab({
  project,
  onEditTarget,
}: {
  project: ComputeProject;
  onEditTarget: (target: ComputeTarget) => void;
}) {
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
    targets.length && !project.stopped ? 3000 : false,
  );
  const { query: routeQuery, routes } = useComputeRoutes(project.id);
  const nodes = useQuery({
    queryKey: computeExecutorsKey,
    queryFn: () => NodeService.listNodes(),
    enabled: targets.length > 0,
    refetchInterval: targets.length ? 10000 : false,
  });
  const history = deploymentsQuery.data?.pages.flat() ?? [];
  const missingTargets = [
    ...new Set(
      targets
        .map((target) => target.deployment_id)
        .filter((id) => !history.some((deployment) => deployment.id === id)),
    ),
  ];
  const targetQueries = useQueries({
    queries: missingTargets.map((id) => ({
      queryKey: computeDeploymentKey(project.id, id),
      queryFn: () => ComputeService.getDeployment(project.id, id),
      enabled: deploymentsQuery.data != null,
      refetchInterval: 3000,
    })),
  });
  const deployments = [
    ...history,
    ...targetQueries.flatMap(({ data }) => (data ? [data] : [])),
  ];
  const now = Math.max(
    deploymentsQuery.dataUpdatedAt,
    ...targetQueries.map((query) => query.dataUpdatedAt),
  );
  const detailPath = `/compute/detail?id=${project.id}`;
  const regionName = (regionId: number) =>
    regionId === 0
      ? t('mainRegion')
      : (tags.data?.find((tag) => tag.id === regionId)?.name ?? `#${regionId}`);

  const nodesById = new Map(nodes.data?.map((node) => [node.id, node]));
  const regions = targets.map((target) => {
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
    const rows: InstanceStatusRow[] = [...matchedIds]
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
              nodes.isSuccess &&
              (!node ||
                !isExecutorInRegion(
                  node,
                  project.owner_user_id,
                  target.region_id,
                )),
          ),
        };
      });
    return {
      target,
      rows,
      ready: rows.filter((row) => row.ready).length,
      hasTarget: deployments.some((item) => item.id === target.deployment_id),
    };
  });
  const loadingInstances =
    nodes.isPending ||
    deploymentsQuery.isPending ||
    targetQueries.some((query) => query.isLoading);
  const domains = routes.reduce(
    (count, route) => count + route.zone_domains.length,
    0,
  );

  return (
    <div className='flex flex-col gap-3'>
      <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-2'>
        <h2 className='text-sm font-semibold'>{t('executionRegions')}</h2>
        <Link
          href={`${detailPath}&tab=domains`}
          className='text-sm text-primary underline-offset-4 hover:underline'
        >
          {routeQuery.isSuccess
            ? t('boundDomains', { count: domains })
            : t('manageDomains')}
        </Link>
      </div>
      {(deploymentsQuery.isError ||
        nodes.isError ||
        routeQuery.isError ||
        tags.isError ||
        targetQueries.some((query) => query.isError)) && (
        <ErrorInline
          message={t('overviewPartial')}
          onRetry={() => {
            if (targets.length) {
              void deploymentsQuery.refetch();
              void tags.refetch();
              void nodes.refetch();
              for (const query of targetQueries) {
                if (query.isError) void query.refetch();
              }
            }
            void routeQuery.refetch();
          }}
        />
      )}
      {!targets.length ? (
        <EmptyStateWithBorder compact description={t('noDeploymentTargets')} />
      ) : loadingInstances ? (
        <LoadingStateWithBorder />
      ) : (
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className='min-w-32'>{t('executor')}</TableHead>
                <TableHead>{t('state')}</TableHead>
                <TableHead>{t('servingVersion')}</TableHead>
                <TableHead>{t('cpuMillis')}</TableHead>
                <TableHead>{t('memoryAvailable')}</TableHead>
                <TableHead>{t('freeSlots')}</TableHead>
                <TableHead>{t('coremark')}</TableHead>
              </TableRow>
            </TableHeader>
            {regions.map(({ target, rows, ready, hasTarget }) => (
              <TableBody
                key={target.region_id}
                className='[&_tr:last-child]:border-b'
              >
                <TableRow className='bg-muted/35 hover:bg-muted/35'>
                  <TableHead
                    colSpan={7}
                    scope='rowgroup'
                    className='h-auto py-2 whitespace-normal'
                  >
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
                        <span className='font-semibold wrap-anywhere'>
                          {regionName(target.region_id)}
                        </span>
                        <span className='text-xs text-muted-foreground'>
                          {t('targetVersion', {
                            version: target.deployment_id,
                          })}
                        </span>
                        <span className='text-xs text-muted-foreground tabular-nums'>
                          {project.stopped
                            ? t('stopped')
                            : hasTarget && nodes.isSuccess
                              ? t('regionProgress', {
                                  ready,
                                  total: rows.length,
                                })
                              : t('unavailable')}
                        </span>
                        {Boolean(target.executor_nodes?.length) && (
                          <span className='text-xs text-muted-foreground'>
                            {t('selectExecutors')}
                          </span>
                        )}
                      </div>
                      <Button
                        variant='ghost'
                        size='xs'
                        onClick={() => onEditTarget(target)}
                        aria-label={`${regionName(target.region_id)} · ${t('deploymentTargetSettings')}`}
                      >
                        <Settings2 data-icon='inline-start' />
                        {t('deploymentTargetSettings')}
                      </Button>
                    </div>
                  </TableHead>
                </TableRow>
                {rows.length === 0 && (
                  <TableRow>
                    <TableCell
                      colSpan={7}
                      className='py-3 text-xs text-muted-foreground'
                    >
                      {t(
                        hasTarget && nodes.isSuccess
                          ? 'noExecutors'
                          : 'unavailable',
                      )}
                    </TableCell>
                  </TableRow>
                )}
                {rows.map((row) => {
                  const node = row.node;
                  const capacity = node?.compute_capacity;
                  const versionLabel = row.servingDeploymentId
                    ? `#${row.servingDeploymentId}`
                    : '—';
                  const statusBadge = project.stopped
                    ? { tone: 'neutral' as const, label: t('stopped') }
                    : row.unavailable
                      ? { tone: 'neutral' as const, label: t('unavailable') }
                      : row.ready
                        ? {
                            tone: 'success' as const,
                            label: topology('versionLoaded'),
                          }
                        : row.offline
                          ? {
                              tone: 'neutral' as const,
                              label: t('offlinePendingSync'),
                            }
                          : !hasTarget
                            ? {
                                tone: 'neutral' as const,
                                label: t('unavailable'),
                              }
                            : row.servingDeploymentId
                              ? {
                                  tone: 'warning' as const,
                                  label: t('rollingDeployment'),
                                }
                              : {
                                  tone: 'info' as const,
                                  label: t('rollingDeployment'),
                                };
                  return (
                    <TableRow key={row.nodeId}>
                      <TableCell className='max-w-56 whitespace-normal wrap-anywhere'>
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
                      <TableCell>
                        <StatusBadge tone={statusBadge.tone}>
                          {statusBadge.label}
                        </StatusBadge>
                      </TableCell>
                      <TableCell className='font-mono tabular-nums'>
                        {versionLabel}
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
            ))}
          </Table>
        </DataTableFrame>
      )}
    </div>
  );
}
