'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useLocale, useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { TrendChart } from '@/components/data/trend-chart';
import { Button } from '@/components/ui/button';
import { NodeService } from '@/lib/services/openflare';
import {
  ComputeService,
  computeDeploymentsKey,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

import { useComputePages } from '../../components/compute-data';

export function ExecutionMetrics({
  projectId,
  hours,
}: {
  projectId: number;
  hours: number;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const locale = useLocale();
  const [version, setVersion] = useState(0);
  const [node, setNode] = useState('');
  const deployments = useComputePages(
    computeDeploymentsKey(projectId),
    (before) => ComputeService.listDeployments(projectId, before),
  );
  const versions = deployments.data?.pages.flat() ?? [];
  const nodeIds = new Set(
    versions.flatMap((deployment) => [
      deployment.executor_node_id,
      ...(deployment.replicas ?? []).map((replica) => replica.executor_node_id),
    ]),
  );
  const nodes = useQuery({
    queryKey: ['openflare', 'compute-executors'],
    queryFn: () => NodeService.listNodes(),
  });
  const execution = useQuery({
    queryKey: [
      'openflare',
      'compute-execution-metrics',
      projectId,
      hours,
      version,
      node,
    ],
    queryFn: () => ComputeService.getMetrics(projectId, hours, version, node),
  });
  const reported = execution.data;
  const interval = hours === 1 ? 300 : 3600;
  const rows = reported?.length
    ? Array.from(
        {
          length:
            Math.round(
              (reported.at(-1)!.bucket_epoch - reported[0].bucket_epoch) /
                interval,
            ) + 1,
        },
        (_, index) => {
          const epoch = reported[0].bucket_epoch + interval * index;
          return (
            reported.find((row) => row.bucket_epoch === epoch) ?? {
              bucket_epoch: epoch,
              executions: 0,
              failures: 0,
              cancelled: 0,
              cpu_micros: 0,
              elapsed_micros: 0,
            }
          );
        },
      )
    : [];
  const total = rows.reduce(
    (totals, row) => ({
      calls: totals.calls + row.executions,
      errors: totals.errors + row.failures,
      cancelled: totals.cancelled + row.cancelled,
      cpu: totals.cpu + row.cpu_micros,
      elapsed: totals.elapsed + row.elapsed_micros,
    }),
    { calls: 0, errors: 0, cancelled: 0, cpu: 0, elapsed: 0 },
  );
  const count = new Intl.NumberFormat(locale);
  const milliseconds = new Intl.NumberFormat(locale, {
    style: 'unit',
    unit: 'millisecond',
    maximumFractionDigits: 3,
  });
  const clock = new Intl.DateTimeFormat(locale, {
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
  const values = [
    [t('executionCount'), count.format(total.calls)],
    [t('executionErrors'), count.format(total.errors)],
    [t('executionCancelled'), count.format(total.cancelled)],
    [
      t('meanCPU'),
      milliseconds.format(total.cpu / (1000 * (total.calls || 1))),
    ],
    [
      t('meanElapsed'),
      milliseconds.format(total.elapsed / (1000 * (total.calls || 1))),
    ],
  ];
  const selector = 'h-9 min-w-0 rounded-md border bg-background px-2';

  return (
    <section className='flex min-w-0 flex-col gap-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h2 className='text-sm font-semibold'>{t('executionMetrics')}</h2>
        <div className='flex min-w-0 flex-wrap items-center gap-2 text-sm'>
          <select
            aria-label={t('version')}
            className={selector}
            value={version}
            onChange={(event) => setVersion(Number(event.target.value))}
          >
            <option value={0}>{t('allVersions')}</option>
            {versions.map((deployment) => (
              <option key={deployment.id} value={deployment.id}>
                #{deployment.id}
              </option>
            ))}
          </select>
          {deployments.hasNextPage && (
            <Button
              variant='outline'
              size='sm'
              disabled={deployments.isFetchingNextPage}
              onClick={() => void deployments.fetchNextPage()}
            >
              {t('moreVersions')}
            </Button>
          )}
          <select
            aria-label={t('executor')}
            className={`${selector} max-w-full`}
            value={node}
            onChange={(event) => setNode(event.target.value)}
          >
            <option value=''>{t('allExecutors')}</option>
            {nodes.data
              ?.filter((item) => nodeIds.has(item.id))
              .map((item) => (
                <option key={item.node_id} value={item.node_id}>
                  {item.name || item.node_id}
                </option>
              ))}
          </select>
        </div>
      </div>
      {(deployments.isError || nodes.isError) && (
        <ErrorInline
          message={t('metricsFiltersFailed')}
          onRetry={() =>
            void Promise.all([deployments.refetch(), nodes.refetch()])
          }
        />
      )}
      {execution.isPending ? (
        <LoadingStateWithBorder />
      ) : execution.isError ? (
        <ErrorInline
          message={getErrorMessage(execution.error, common('loadFailed'))}
          onRetry={() => void execution.refetch()}
        />
      ) : rows.length === 0 ? (
        <EmptyStateWithBorder description={t('noExecutions')} />
      ) : (
        <>
          <dl className='grid grid-cols-2 gap-4 rounded-lg border border-dashed p-4 md:grid-cols-3 xl:grid-cols-5'>
            {values.map(([label, value]) => (
              <div key={label} className='min-w-0'>
                <dt className='text-xs text-muted-foreground'>{label}</dt>
                <dd className='mt-1 break-words text-lg font-semibold tabular-nums'>
                  {value}
                </dd>
              </div>
            ))}
          </dl>
          <div className='rounded-lg border border-dashed p-2'>
            <TrendChart
              labels={rows.map((row) =>
                clock.format(new Date(row.bucket_epoch * 1000)),
              )}
              series={[
                {
                  label: t('executionCount'),
                  color: 'primary',
                  values: rows.map((row) => row.executions),
                },
                {
                  label: t('executionErrors'),
                  color: 'destructive',
                  values: rows.map((row) => row.failures),
                },
              ]}
              showSummary={false}
            />
          </div>
        </>
      )}
    </section>
  );
}
