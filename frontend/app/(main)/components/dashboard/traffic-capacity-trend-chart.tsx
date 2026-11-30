'use client';

import { useTranslations } from 'next-intl';

import { TrendChart } from '@/components/data/trend-chart';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import type {
  CapacityTrendPoint,
  NetworkTrendPoint,
} from '@/lib/services/openflare';

import { formatBytes, formatPercent, formatTrendHour } from './dashboard-utils';

/** 业务流量（来自访问日志）与容量趋势（节点 Agent 宿主机指标）合并展示。 */
export function TrafficCapacityTrendChart({
  networkPoints,
  capacityPoints,
}: {
  networkPoints: NetworkTrendPoint[];
  capacityPoints: CapacityTrendPoint[];
}) {
  const t = useTranslations('dashboard.trafficCapacity');
  const tc = useTranslations('dashboard.capacityTrend');
  return (
    <Card className='min-w-0'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>{t('title')}</CardTitle>
      </CardHeader>
      <CardContent className='flex flex-col gap-6'>
        <TrendChart
          labels={networkPoints.map((point) =>
            formatTrendHour(point.bucket_started_at),
          )}
          metricStyle
          summaryScope='total'
          summaryHint={t('networkHint')}
          yAxisValueFormatter={formatBytes}
          series={[
            {
              label: t('received'),
              values: networkPoints.map((point) => point.bytes_received),
              valueFormatter: formatBytes,
            },
            {
              label: t('provided'),
              values: networkPoints.map((point) => point.bytes_provided),
              valueFormatter: formatBytes,
            },
          ]}
        />

        <TrendChart
          labels={capacityPoints.map((point) =>
            formatTrendHour(point.bucket_started_at),
          )}
          metricStyle
          summaryScope='average'
          summaryHint={t('capacityHint')}
          yAxisValueFormatter={formatPercent}
          series={[
            {
              label: tc('avgCpu'),
              values: capacityPoints.map(
                (point) => point.average_cpu_usage_percent,
              ),
              valueFormatter: formatPercent,
            },
            {
              label: tc('avgMemory'),
              values: capacityPoints.map(
                (point) => point.average_memory_usage_percent,
              ),
              valueFormatter: formatPercent,
            },
          ]}
        />
      </CardContent>
    </Card>
  );
}
