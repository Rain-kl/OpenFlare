'use client';

import { useQuery } from '@tanstack/react-query';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  KeyValueGrid,
  LoadingStateWithBorder,
} from '@/components/common';
import { useChartThemePalette } from '@/components/data/chart-theme';
import {
  MetricTrendCard,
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
  const rtts = links.map((link) => link.rtt_ms).filter((rtt) => rtt >= 0);
  const buckets = [0, 0, 0, 0];
  for (const rtt of rtts) {
    const index = rtt < 20 ? 0 : rtt < 50 ? 1 : rtt < 100 ? 2 : 3;
    buckets[index] += 1;
  }

  return (
    <section aria-labelledby='edge-tunnel-observations' className='space-y-3'>
      <h2 id='edge-tunnel-observations' className='font-semibold'>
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
          <KeyValueGrid
            columns={3}
            dashed={false}
            className='rounded-lg border border-dashed'
            items={[
              {
                label: t('tunnels'),
                value: new Set(links.map((link) => link.tunnel_id)).size,
                mono: true,
              },
              { label: t('verifiedLinks'), value: links.length, mono: true },
              {
                label: t('primaryLinks'),
                value: links.filter((link) => link.primary_link).length,
                mono: true,
              },
            ]}
          />
          {links.length === 0 ? (
            <EmptyInline message={t('noLinks')} />
          ) : (
            <div className='grid gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)] xl:items-start'>
              <DataTableFrame>
                <Table>
                  <caption className='sr-only'>{t('verifiedLinks')}</caption>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('tunnel')}</TableHead>
                      <TableHead>{t('connector')}</TableHead>
                      <TableHead>{t('role')}</TableHead>
                      <TableHead className='text-right'>{t('rtt')}</TableHead>
                      <TableHead>{t('lastVerified')}</TableHead>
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
                          {link.rtt_ms >= 0
                            ? t('rttValue', { ms: link.rtt_ms })
                            : '—'}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {link.relay_verified_at
                            ? formatDateTime(link.relay_verified_at)
                            : '—'}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTableFrame>
              <MetricTrendCard
                title={t('rttDistribution')}
                readout={t('rttUnit')}
                emptyText={t('noRtt')}
                hasData={rtts.length > 0}
                option={{
                  ...metricTrendBase(
                    ['0–19', '20–49', '50–99', '100+'],
                    palette,
                  ),
                  animation: false,
                  legend: { show: false },
                  tooltip: {
                    trigger: 'axis',
                    renderMode: 'richText',
                    backgroundColor: palette.popover,
                    borderColor: palette.border,
                    textStyle: { color: palette.popoverForeground },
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
                      barMaxWidth: 36,
                    },
                  ],
                }}
              />
            </div>
          )}
        </>
      )}
    </section>
  );
}
