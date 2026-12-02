'use client';

import { useQuery } from '@tanstack/react-query';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { useChartThemePalette } from '@/components/data/chart-theme';
import {
  MetricTrendPlot,
  metricTrendBase,
} from '@/components/data/metric-trend-chart';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { TunnelService, tunnelQueryKey } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

export function EdgeNodeTunnelObservations({ nodeId }: { nodeId: number }) {
  const t = useTranslations('nodes.edge.tunnel');
  const palette = useChartThemePalette();
  const topology = useQuery({
    queryKey: [...tunnelQueryKey, 'topology'],
    queryFn: () => TunnelService.getTopology(),
    refetchInterval: (query) =>
      query.state.status === 'error' ? false : 15000,
  });
  const links = (topology.data?.attachments ?? []).filter(
    (link) =>
      link.edge_node_id === nodeId &&
      link.state === 'active' &&
      link.relay_verified_at &&
      link.lease_expires_at &&
      Date.parse(link.lease_expires_at) > topology.dataUpdatedAt,
  );
  const tunnelNames = new Map(
    topology.data?.tunnels.map((tunnel) => [tunnel.id, tunnel.name]),
  );
  const connectorNames = new Map(
    topology.data?.connectors.map((connector) => [
      connector.connector_id,
      connector.hostname,
    ]),
  );
  const buckets = [0, 0, 0, 0];
  const tunnelIds = new Set<number>();
  let primaryLinks = 0;
  for (const link of links) {
    tunnelIds.add(link.tunnel_id);
    if (link.primary_link) primaryLinks += 1;
    if (link.rtt_ms > 0) {
      const rtt = link.rtt_ms;
      const index = rtt < 20 ? 0 : rtt < 50 ? 1 : rtt < 100 ? 2 : 3;
      buckets[index] += 1;
    }
  }
  const metrics = [
    { label: t('tunnels'), value: tunnelIds.size },
    { label: t('verifiedLinks'), value: links.length },
    { label: t('primaryLinks'), value: primaryLinks },
  ];
  const chartBase = metricTrendBase(
    ['0–19', '20–49', '50–99', '100+'],
    palette,
  );

  return (
    <section aria-labelledby='edge-tunnel-observations' className='space-y-3'>
      <h2 id='edge-tunnel-observations' className='text-base font-semibold'>
        {t('observabilityTitle')}
      </h2>
      {topology.isError && (
        <ErrorInline
          message={t('loadFailed')}
          onRetry={() => void topology.refetch()}
        />
      )}
      {topology.isPending && (
        <LoadingStateWithBorder description={t('loading')} />
      )}
      {topology.data && (
        <>
          <div className='rounded-lg border border-dashed bg-card lg:grid lg:grid-cols-[minmax(11rem,1fr)_minmax(0,3fr)]'>
            <dl className='grid grid-cols-3 gap-3 px-4 py-4 lg:grid-cols-1 lg:gap-4 lg:px-5'>
              {metrics.map(({ label, value }) => (
                <div key={label}>
                  <dt className='text-xs text-muted-foreground'>{label}</dt>
                  <dd className='mt-1 text-xl leading-none font-semibold tabular-nums md:text-2xl'>
                    {value}
                  </dd>
                </div>
              ))}
            </dl>
            <div className='min-w-0 border-t border-dashed px-4 py-4 lg:border-t-0 lg:border-l lg:px-5'>
              {links.length === 0 ? (
                <EmptyInline
                  className='h-full min-h-24'
                  message={t('noLinks')}
                />
              ) : (
                <>
                  <div className='flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1'>
                    <h3 className='text-sm font-medium'>
                      {t('rttDistribution')}
                    </h3>
                    <span className='text-xs text-muted-foreground'>
                      {t('rttUnit')}
                    </span>
                  </div>
                  <MetricTrendPlot
                    emptyText={t('noRtt')}
                    hasData={buckets.some((count) => count > 0)}
                    option={{
                      ...chartBase,
                      animation: false,
                      legend: { show: false },
                      xAxis: { ...chartBase.xAxis, boundaryGap: true },
                      tooltip: {
                        ...chartBase.tooltip,
                        renderMode: 'richText',
                      },
                      yAxis: {
                        type: 'value',
                        minInterval: 1,
                        axisLabel: { color: palette.mutedForeground },
                        splitLine: { lineStyle: { color: palette.border } },
                      },
                      series: [
                        {
                          type: 'bar',
                          name: t('verifiedLinks'),
                          data: buckets,
                          itemStyle: { color: palette.series[0] },
                          barMaxWidth: 44,
                        },
                      ],
                    }}
                  />
                </>
              )}
            </div>
          </div>
          {links.length > 0 && (
            <div className='space-y-3 pt-3'>
              <h3
                id='edge-tunnel-link-details'
                className='text-sm font-semibold'
              >
                {t('linkDetails')}
              </h3>
              <DataTableFrame>
                <Table aria-labelledby='edge-tunnel-link-details'>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('tunnel')}</TableHead>
                      <TableHead>{t('connector')}</TableHead>
                      <TableHead>{t('role')}</TableHead>
                      <TableHead className='text-right'>{t('rtt')}</TableHead>
                      <TableHead className='text-right'>
                        {t('lastVerified')}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {links.map((link) => (
                      <TableRow key={link.id}>
                        <TableCell>
                          <Link
                            className='font-medium hover:underline'
                            href={`/tunnels/detail?id=${link.tunnel_id}`}
                          >
                            {tunnelNames.get(link.tunnel_id) ?? link.tunnel_id}
                          </Link>
                        </TableCell>
                        <TableCell title={link.connector_id}>
                          {connectorNames.get(link.connector_id) ||
                            link.connector_id.slice(0, 8)}
                        </TableCell>
                        <TableCell>
                          {t(link.primary_link ? 'primary' : 'backup')}
                        </TableCell>
                        <TableCell className='text-right font-mono'>
                          {link.rtt_ms > 0
                            ? t('rttValue', { ms: link.rtt_ms })
                            : '—'}
                        </TableCell>
                        <TableCell className='text-right tabular-nums'>
                          {link.relay_verified_at ? (
                            <time dateTime={link.relay_verified_at}>
                              {formatDateTime(link.relay_verified_at)}
                            </time>
                          ) : (
                            '—'
                          )}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTableFrame>
            </div>
          )}
        </>
      )}
    </section>
  );
}
