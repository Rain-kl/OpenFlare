'use client';

import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';
import { Cpu } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useMemo } from 'react';

import { EmptyInline, SectionCard, StatusBadge } from '@/components/common';
import {
  escapeChartHtml,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import type {
  NodeFleetRange,
  NodeFleetSummary,
  NodeFleetThresholds,
  NodeFleetTrendPoint,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import { formatBucketTick, formatPercentValue } from './fleet-utils';

function WaterlineMiniChart({
  title,
  current,
  peakNode,
  peakPct,
  overWarnCount,
  warnAt,
  critAt,
  color,
  labels,
  values,
}: {
  title: string;
  current: number | null;
  peakNode?: string;
  peakPct?: number | null;
  overWarnCount: number;
  warnAt: number;
  critAt: number;
  color: string;
  labels: string[];
  values: Array<number | null>;
}) {
  const t = useTranslations('nodeObservability.charts');
  const palette = useChartThemePalette();
  const hasData = values.some((v) => v != null);

  const option = useMemo<EChartsOption>(
    () => ({
      animationDuration: 250,
      grid: { left: 6, right: 8, top: 10, bottom: 20, containLabel: true },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: { color: palette.popoverForeground, fontSize: 12 },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (items.length === 0) return '';
          const first = items[0] as {
            axisValueLabel?: string;
            value?: number | null;
          };
          const val =
            first.value == null ? '—' : `${Number(first.value).toFixed(1)}%`;
          return [
            escapeChartHtml(String(first.axisValueLabel ?? '')),
            `${escapeChartHtml(title)}: <strong>${escapeChartHtml(val)}</strong>`,
            escapeChartHtml(t('thresholdRef', { warn: warnAt, crit: critAt })),
          ].join('<br/>');
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: labels,
        axisLine: { lineStyle: { color: palette.border } },
        axisTick: { show: false },
        axisLabel: { color: palette.mutedForeground, fontSize: 10 },
      },
      yAxis: {
        type: 'value',
        min: 0,
        max: 100,
        interval: 50,
        axisLabel: {
          color: palette.mutedForeground,
          fontSize: 10,
          formatter: '{value}%',
        },
        splitLine: { lineStyle: { color: palette.border, type: 'dashed' } },
      },
      series: [
        {
          name: title,
          type: 'line',
          smooth: true,
          showSymbol: false,
          connectNulls: true,
          lineStyle: { width: 1.8, color },
          itemStyle: { color },
          areaStyle: { opacity: 0.12, color },
          markLine: {
            silent: true,
            symbol: 'none',
            label: { show: false },
            data: [
              {
                yAxis: warnAt,
                lineStyle: {
                  color: palette.series[2],
                  type: 'dashed',
                  width: 1,
                },
              },
              {
                yAxis: critAt,
                lineStyle: {
                  color: palette.destructive,
                  type: 'dashed',
                  width: 1,
                },
              },
            ],
          },
          data: values.map((v) => (v == null ? null : Number(v.toFixed(1)))),
        },
      ],
    }),
    [color, critAt, labels, palette, t, title, values, warnAt],
  );

  return (
    <div className='flex min-w-0 flex-col gap-2 px-4 py-3'>
      <div className='flex items-center justify-between gap-2 text-xs'>
        <span className='font-semibold text-foreground'>{title}</span>
        <span
          className={cn(
            'font-mono font-semibold tabular-nums',
            current != null && current >= critAt
              ? 'text-destructive'
              : current != null && current >= warnAt
                ? 'text-warning'
                : 'text-foreground',
          )}
        >
          {formatPercentValue(current, 1)}
        </span>
      </div>
      {hasData ? (
        <ReactECharts
          option={option}
          notMerge
          lazyUpdate
          style={{ height: 132, width: '100%' }}
        />
      ) : (
        <div className='flex h-[132px] items-center justify-center'>
          <EmptyInline message={t('noSeriesData')} />
        </div>
      )}
      <div className='flex flex-wrap items-center justify-between gap-1 text-xs text-muted-foreground tabular-nums'>
        <span className='truncate'>
          {peakNode && peakPct != null
            ? t('peakNode', { name: peakNode, value: peakPct.toFixed(1) })
            : t('noOnlineNode')}
        </span>
        <span
          className={overWarnCount > 0 ? 'font-medium text-warning' : undefined}
        >
          {overWarnCount > 0
            ? t('overWarn', { count: overWarnCount, warn: warnAt })
            : t('allHealthyRange')}
        </span>
      </div>
    </div>
  );
}

export function FleetResourceWaterlines({
  summary,
  trends,
  thresholds,
  range,
}: {
  summary: NodeFleetSummary;
  trends: NodeFleetTrendPoint[];
  thresholds: NodeFleetThresholds;
  range: NodeFleetRange;
}) {
  const t = useTranslations('nodeObservability.charts');
  const palette = useChartThemePalette();
  const labels = useMemo(
    () => trends.map((pt) => formatBucketTick(pt.bucket_started_at, range)),
    [trends, range],
  );

  return (
    <SectionCard
      icon={Cpu}
      title={t('waterlineTitle')}
      description={t('waterlineDesc', {
        warn: thresholds.cpu_warning_pct,
        crit: thresholds.cpu_critical_pct,
      })}
      action={
        <StatusBadge tone='neutral' className='font-mono tabular-nums'>
          {t('waterlineBadge', { count: summary.online_nodes })}
        </StatusBadge>
      }
      contentClassName='p-0'
    >
      <div className='grid grid-cols-1 divide-y divide-dashed border-t border-dashed lg:grid-cols-3 lg:divide-x lg:divide-y-0'>
        <WaterlineMiniChart
          title={t('cpuTitle')}
          current={summary.avg_cpu_percent}
          peakNode={summary.peak_cpu_node}
          peakPct={summary.peak_cpu_percent}
          overWarnCount={summary.high_cpu_nodes}
          warnAt={thresholds.cpu_warning_pct}
          critAt={thresholds.cpu_critical_pct}
          color={palette.series[0]}
          labels={labels}
          values={trends.map((pt) => pt.avg_cpu_percent)}
        />
        <WaterlineMiniChart
          title={t('memTitle')}
          current={summary.avg_memory_percent}
          peakNode={summary.peak_memory_node}
          peakPct={summary.peak_memory_percent}
          overWarnCount={summary.high_memory_nodes}
          warnAt={thresholds.memory_warning_pct}
          critAt={thresholds.memory_critical_pct}
          color={palette.series[1]}
          labels={labels}
          values={trends.map((pt) => pt.avg_memory_percent)}
        />
        <WaterlineMiniChart
          title={t('diskTitle')}
          current={summary.avg_storage_percent}
          peakNode={summary.peak_storage_node}
          peakPct={summary.peak_storage_percent}
          overWarnCount={summary.high_storage_nodes}
          warnAt={thresholds.storage_warning_pct}
          critAt={thresholds.storage_critical_pct}
          color={palette.series[2]}
          labels={labels}
          values={trends.map((pt) => pt.avg_storage_percent)}
        />
      </div>
    </SectionCard>
  );
}
