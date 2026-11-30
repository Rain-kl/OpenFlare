'use client';

import type { EChartsOption } from 'echarts';
import { useTranslations } from 'next-intl';

import { useChartThemePalette } from '@/components/data/chart-theme';
import {
  MetricTrendCard,
  metricTrendBase,
} from '@/components/data/metric-trend-chart';
import type { DiskIOTrendPoint } from '@/lib/services/openflare';
import { formatBytesPerSecond } from '@/lib/utils/metrics';

import { formatTrendHour } from '../../components/dashboard/dashboard-utils';

// Each point contains the total bytes transferred in one hour.
const DISK_BUCKET_SECONDS = 3600;

function diskBytesToRate(bytes: number) {
  return bytes > 0 ? bytes / DISK_BUCKET_SECONDS : 0;
}

function average(values: number[]) {
  return values.reduce((total, value) => total + value, 0) / values.length;
}

export function DiskIOTrendChart({ points }: { points: DiskIOTrendPoint[] }) {
  const t = useTranslations('nodes');
  const palette = useChartThemePalette();
  const hasData = points.length > 0;
  const labels = points.map((point) =>
    formatTrendHour(point.bucket_started_at),
  );
  const readRates = points.map((point) =>
    diskBytesToRate(point.disk_read_bytes),
  );
  const writeRates = points.map((point) =>
    diskBytesToRate(point.disk_write_bytes),
  );
  const base = metricTrendBase(labels, palette);
  const option: EChartsOption = {
    ...base,
    tooltip: {
      ...base.tooltip,
      valueFormatter: (value) => formatBytesPerSecond(Number(value)),
    },
    yAxis: {
      type: 'value',
      min: 0,
      splitNumber: 4,
      axisLabel: {
        color: palette.mutedForeground,
        fontSize: 10,
        formatter: (value: number) => formatBytesPerSecond(value),
      },
      splitLine: { lineStyle: { color: palette.border, type: 'dashed' } },
    },
    series: [
      {
        name: t('diskIo.read'),
        type: 'line',
        smooth: true,
        showSymbol: points.length === 1,
        lineStyle: { width: 2, color: palette.series[2] },
        itemStyle: { color: palette.series[2] },
        data: readRates,
      },
      {
        name: t('diskIo.write'),
        type: 'line',
        smooth: true,
        showSymbol: points.length === 1,
        lineStyle: { width: 2, color: palette.series[3] },
        itemStyle: { color: palette.series[3] },
        data: writeRates,
      },
    ],
  };

  return (
    <MetricTrendCard
      title={t('diskIo.title')}
      description={t('diskIo.description')}
      readout={
        hasData ? (
          <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
            <span>{t('diskIo.summaryHint')}</span>
            <span>
              {t('diskIo.read')} {formatBytesPerSecond(average(readRates))}
            </span>
            <span>
              {t('diskIo.write')} {formatBytesPerSecond(average(writeRates))}
            </span>
          </div>
        ) : (
          '—'
        )
      }
      option={option}
      emptyText={t('overview.noLoadData')}
      hasData={hasData}
    />
  );
}
