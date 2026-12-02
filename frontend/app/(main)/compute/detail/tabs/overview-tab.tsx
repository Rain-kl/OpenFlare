'use client';

import Link from 'next/link';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { DataTableFrame, ErrorInline, StatusBadge } from '@/components/common';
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
} from '@/lib/services/openflare';
import {
  ComputeService,
  computeDeploymentKey,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { formatBytes } from '@/lib/utils/metrics';

import { useComputeRoutes } from './domains-tab';

export function OverviewTab({ project }: { project: ComputeProject }) {
  const t = useTranslations('compute');
  const topology = useTranslations('networkTopology');
  const targets = project.targets ?? [];
  const version = targets.length ? null : project.active_deployment_id;
  const tags = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
    enabled: targets.length > 0,
  });
  const deployment = useQuery({
    queryKey: computeDeploymentKey(project.id, version),
    queryFn: () => ComputeService.getDeployment(project.id, version ?? 0),
    enabled: version != null,
    refetchInterval: 10000,
  });
  const { query: routeQuery, routes } = useComputeRoutes(project.id);
  const nodes = useQuery({
    queryKey: ['openflare', 'compute-executors'],
    queryFn: () => NodeService.listNodes(),
    refetchInterval: 10000,
  });
  const active = deployment.data;
  const replicas = active?.replicas ?? [];
  const detailPath = `/compute/detail?id=${project.id}`;

  return (
    <div className='flex flex-col gap-5'>
      <div className='grid gap-4 rounded-lg border border-dashed p-4 sm:grid-cols-3'>
        {targets.length ? (
          <div className='sm:col-span-2'>
            <p className='text-xs text-muted-foreground'>
              {t('targetVersions')}
            </p>
            <dl className='mt-1 space-y-1'>
              {targets.map((target) => (
                <div
                  className='flex items-baseline gap-3'
                  key={target.region_id}
                >
                  <dt className='text-sm'>
                    {target.region_id === 0
                      ? t('mainRegion')
                      : (tags.data?.find((tag) => tag.id === target.region_id)
                          ?.name ?? `#${target.region_id}`)}
                  </dt>
                  <dd className='font-mono font-semibold'>
                    #{target.deployment_id}
                  </dd>
                </div>
              ))}
            </dl>
          </div>
        ) : (
          <>
            <div>
              <p className='text-xs text-muted-foreground'>
                {t('activeVersion')}
              </p>
              <p className='mt-1 font-mono text-lg font-semibold'>
                {version ? `#${version}` : '—'}
              </p>
            </div>
            <div>
              <p className='text-xs text-muted-foreground'>{t('runtime')}</p>
              <p className='mt-1 text-lg font-semibold'>
                {active?.runtime ?? '—'}
              </p>
            </div>
          </>
        )}
        <div>
          <p className='text-xs text-muted-foreground'>{t('domains')}</p>
          <p className='mt-1 text-lg font-semibold'>
            {routeQuery.isSuccess
              ? routes.reduce(
                  (count, route) => count + route.zone_domains.length,
                  0,
                )
              : '—'}
          </p>
        </div>
      </div>
      {targets.length > 0 || version == null ? (
        <Button asChild className='self-start' size='sm'>
          <Link href={`${detailPath}&tab=deployments`}>
            {t('manageDeployments')}
          </Link>
        </Button>
      ) : null}
      {(deployment.isError ||
        nodes.isError ||
        routeQuery.isError ||
        tags.isError) && (
        <ErrorInline
          message={t('overviewPartial')}
          onRetry={() => {
            if (version != null) void deployment.refetch();
            if (targets.length) void tags.refetch();
            void nodes.refetch();
            void routeQuery.refetch();
          }}
        />
      )}
      {replicas.length > 0 && (
        <section className='flex flex-col gap-3'>
          <h2 className='text-sm font-semibold'>{t('executorResources')}</h2>
          <DataTableFrame>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('executor')}</TableHead>
                  <TableHead>{t('state')}</TableHead>
                  <TableHead>{t('cpuMillis')}</TableHead>
                  <TableHead>{t('memoryAvailable')}</TableHead>
                  <TableHead>{t('freeSlots')}</TableHead>
                  <TableHead>{t('coremark')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {replicas.map((replica) => {
                  const node = nodes.data?.find(
                    (item) => item.id === replica.executor_node_id,
                  );
                  const capacity = node?.compute_capacity;
                  const ready =
                    replica.ready_until &&
                    Date.parse(replica.ready_until) > deployment.dataUpdatedAt;
                  return (
                    <TableRow key={replica.executor_node_id}>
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
                          (node?.name ?? `#${replica.executor_node_id}`)
                        )}
                      </TableCell>
                      <TableCell>
                        <StatusBadge tone={ready ? 'success' : 'warning'}>
                          {ready ? topology('versionLoaded') : t('unavailable')}
                        </StatusBadge>
                      </TableCell>
                      <TableCell>
                        {capacity?.effective_cpu_millis ?? '—'}
                      </TableCell>
                      <TableCell>
                        {capacity
                          ? formatBytes(capacity.memory_available_bytes)
                          : '—'}
                      </TableCell>
                      <TableCell>
                        {capacity
                          ? `${capacity.free_invocation_slots} / ${capacity.invocation_slots}`
                          : '—'}
                      </TableCell>
                      <TableCell>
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
        </section>
      )}
    </div>
  );
}
