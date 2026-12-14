'use client';

import { useTranslations } from 'next-intl';

import { TrendChart } from '@/components/data/trend-chart';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import type {
  CapacityTrendPoint,
  NetworkTrendPoint,
} from '@/lib/services/openflare';

import {
  type DashboardRangeHours,
  dashboardRangeKey,
  formatBytes,
  formatPercent,
  formatTrendHour,
} from './dashboard-utils';

/** 业务流量（来自访问日志）与容量趋势（节点 Agent 宿主机指标）合并展示。 */
export function TrafficCapacityTrendChart({
  networkPoints,
  capacityPoints,
  hours = 24,
}: {
  networkPoints: NetworkTrendPoint[];
  capacityPoints: CapacityTrendPoint[];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.trafficCapacity');
  const tc = useTranslations('dashboard.capacityTrend');
  const tRange = useTranslations('dashboard.range');
  const rangeKey = dashboardRangeKey(hours);
  const rangeLabel = tRange(rangeKey);
  return (
    <Card className='min-w-0'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>
          {t('title', { range: rangeLabel })}
        </CardTitle>
      </CardHeader>
      <CardContent className='flex flex-col gap-6'>
        <TrendChart
          labels={networkPoints.map((point) =>
            formatTrendHour(point.bucket_started_at, hours),
          )}
          metricStyle
          summaryScope='total'
          summaryHint={t('networkHint', { range: rangeLabel })}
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
            formatTrendHour(point.bucket_started_at, hours),
          )}
          metricStyle
          summaryScope='average'
          summaryHint={t('capacityHint', { range: rangeLabel })}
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
