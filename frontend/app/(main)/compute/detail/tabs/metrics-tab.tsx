'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useLocale, useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { TrendChart } from '@/components/data/trend-chart';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { AccessLogService } from '@/lib/services/openflare';
import { formatBytes } from '@/lib/utils/metrics';
import { getErrorMessage } from '@/lib/utils';

import { useComputeRoutes } from './domains-tab';
import { ExecutionMetrics } from './execution-metrics';

export function MetricsTab({ projectId }: { projectId: number }) {
  const t = useTranslations('compute');
  const [hours, setHours] = useState(24);
  return (
    <section className='flex flex-col gap-5'>
      <label className='flex flex-wrap items-center gap-2 self-end text-sm'>
        {t('range')}
        <select
          className='h-9 rounded-md border bg-background px-2'
          value={hours}
          onChange={(event) => setHours(Number(event.target.value))}
        >
          {[1, 24, 168].map((count) => (
            <option key={count} value={count}>
              {t('hours', { count })}
            </option>
          ))}
        </select>
      </label>
      <ExecutionMetrics projectId={projectId} hours={hours} />
      <EdgeTrafficMetrics projectId={projectId} hours={hours} />
    </section>
  );
}

function EdgeTrafficMetrics({
  projectId,
  hours,
}: {
  projectId: number;
  hours: number;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const locale = useLocale();
  const { query: routeQuery, routes } = useComputeRoutes(projectId);
  const hosts = [
    ...new Set(
      routes
        .flatMap((route) => route.zone_domains.map((domain) => domain.domain))
        .filter((domain) => !domain.startsWith('*.')),
    ),
  ].sort();
  const metrics = useQuery({
    queryKey: ['openflare', 'compute-http-metrics', projectId, hours, hosts],
    queryFn: () =>
      AccessLogService.getOverview({
        hosts,
        hours,
        bucket_minutes: hours === 1 ? 5 : 60,
      }),
    enabled: hosts.length > 0,
  });
  const data = metrics.data;
  const codes = data?.status_codes ?? [];
  const series = data?.trends.requests ?? [];
  const clock = new Intl.DateTimeFormat(locale, {
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });

  if (routeQuery.isError || metrics.isError)
    return (
      <ErrorInline
        message={getErrorMessage(
          routeQuery.error ?? metrics.error,
          common('loadFailed'),
        )}
        onRetry={() =>
          void (routeQuery.isError ? routeQuery.refetch() : metrics.refetch())
        }
      />
    );
  if (routeQuery.isPending || (hosts.length > 0 && metrics.isPending))
    return <LoadingStateWithBorder />;
  if (!data)
    return <EmptyStateWithBorder description={t('metricsNeedsDomains')} />;

  return (
    <section className='flex flex-col gap-4'>
      <h2 className='text-sm font-semibold'>{t('edgeTraffic')}</h2>
      <div className='grid gap-4 rounded-lg border border-dashed p-4 sm:grid-cols-2'>
        <div>
          <p className='text-xs text-muted-foreground'>{t('requests')}</p>
          <p className='mt-1 text-lg font-semibold tabular-nums'>
            {data.summary.total_requests.toLocaleString(locale)}
          </p>
        </div>
        <div>
          <p className='text-xs text-muted-foreground'>{t('transfer')}</p>
          <p className='mt-1 text-lg font-semibold tabular-nums'>
            {formatBytes(data.summary.bandwidth_served)}
          </p>
        </div>
      </div>
      {series.length > 0 ? (
        <div className='rounded-lg border border-dashed p-2'>
          <TrendChart
            labels={series.map((point) =>
              clock.format(new Date(point.bucket_started_at)),
            )}
            series={[
              {
                label: t('requests'),
                color: 'primary',
                values: series.map((point) => point.value),
              },
            ]}
            showSummary={false}
          />
        </div>
      ) : (
        <EmptyStateWithBorder description={t('noTraffic')} />
      )}
      {codes.length > 0 && (
        <section className='flex flex-col gap-3'>
          <h3 className='text-sm font-semibold'>{t('topStatusCodes')}</h3>
          <DataTableFrame>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('statusCode')}</TableHead>
                  <TableHead>{t('requests')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {codes.map((code) => (
                  <TableRow key={code.key}>
                    <TableCell className='font-mono'>{code.key}</TableCell>
                    <TableCell className='tabular-nums'>
                      {code.value.toLocaleString(locale)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </DataTableFrame>
        </section>
      )}
    </section>
  );
}
