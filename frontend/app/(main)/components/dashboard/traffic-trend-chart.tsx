'use client';

import { useTranslations } from 'next-intl';

import { TrendChart } from '@/components/data/trend-chart';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import type { TrafficTrendPoint } from '@/lib/services/openflare';

import {
  type DashboardRangeHours,
  dashboardRangeKey,
  formatTrendHour,
} from './dashboard-utils';

export function TrafficTrendChart({
  points,
  hours = 24,
  title,
  description,
  compactSummary,
  metricStyle,
}: {
  points: TrafficTrendPoint[];
  hours?: DashboardRangeHours;
  title?: string;
  description?: string;
  compactSummary?: boolean;
  metricStyle?: boolean;
}) {
  const t = useTranslations('dashboard.trafficTrend');
  const tRange = useTranslations('dashboard.range');
  const rangeKey = dashboardRangeKey(hours);
  const rangeLabel = tRange(rangeKey);
  return (
    <Card className='min-w-0'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>
          {title ?? t('title', { range: rangeLabel })}
        </CardTitle>
        <CardDescription className='text-xs'>
          {description ?? t('description')}
        </CardDescription>
      </CardHeader>
      <CardContent className='flex flex-1 flex-col'>
        <TrendChart
          labels={points.map((point) =>
            formatTrendHour(point.bucket_started_at, hours),
          )}
          summaryScope='total'
          summaryHint={t('summaryHint', { range: rangeLabel })}
          compactSummary={compactSummary}
          metricStyle={metricStyle}
          series={[
            {
              label: t('requests'),
              color: '#f59e0b',
              fillColor: 'rgba(245, 158, 11, 0.18)',
              variant: 'area',
              values: points.map((point) => point.request_count),
            },
            {
              label: t('status2xx'),
              color: '#22c55e',
              values: points.map((point) => point.status_2xx_count),
            },
            {
              label: t('status4xx'),
              color: '#f97316',
              values: points.map((point) => point.status_4xx_count),
            },
            {
              label: t('status5xx'),
              color: '#ef4444',
              values: points.map((point) => point.status_5xx_count),
            },
          ]}
        />
      </CardContent>
    </Card>
  );
}
