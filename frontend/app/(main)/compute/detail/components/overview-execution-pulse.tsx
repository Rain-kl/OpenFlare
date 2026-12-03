'use client';

import { useMemo } from 'react';
import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';
import { Activity, ArrowRight, ScrollText } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';

import { ErrorInline, LoadingState } from '@/components/common';
import {
  escapeChartHtml,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import { metricTrendBase } from '@/components/data/metric-trend-chart';
import { Button } from '@/components/ui/button';
import type { ComputeMetricBucket } from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';
import { calculateNiceAxisMax, formatCompactNumber } from '@/lib/utils/metrics';

import type { ComputeDetailTab } from '../page';

type TooltipParam = {
  axisValueLabel?: string;
  color?: string;
  seriesName?: string;
  value?: number | string | Array<number | string>;
};

function ExecutionPulseChart({
  rows,
  locale,
}: {
  rows: ComputeMetricBucket[];
  locale: string;
}) {
  const t = useTranslations('compute');
  const palette = useChartThemePalette();

  const option = useMemo<EChartsOption>(() => {
    const clock = new Intl.DateTimeFormat(locale, {
      month: 'numeric',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
    const labels = rows.map((row) =>
      clock.format(new Date(row.bucket_epoch * 1000)),
    );
    const executions = rows.map((row) => row.executions);
    const failures = rows.map((row) => row.failures);
    const maxValue = calculateNiceAxisMax([...executions, ...failures]);
    const base = metricTrendBase(labels, palette);
    const numberFmt = new Intl.NumberFormat(locale);

    return {
      ...base,
      grid: { left: 8, right: 12, top: 14, bottom: 10, containLabel: true },
      legend: { show: false },
      tooltip: {
        ...base.tooltip,
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? (params as TooltipParam[]) : [];
          if (!items.length) return '';
          const header = escapeChartHtml(items[0]?.axisValueLabel ?? '');
          const lines = items.map((item) => {
            const raw = Array.isArray(item.value) ? item.value[1] : item.value;
            const numeric = typeof raw === 'number' ? raw : Number(raw ?? 0);
            const dotColor = escapeChartHtml(
              item.color ?? palette.mutedForeground,
            );
            const name = escapeChartHtml(item.seriesName ?? '');
            const formatted = Number.isFinite(numeric)
              ? escapeChartHtml(numberFmt.format(numeric))
              : '—';
            return `<span style="display:inline-flex;align-items:center;gap:6px;"><span style="display:inline-block;width:7px;height:7px;border-radius:9999px;background:${dotColor};"></span><span>${name}</span><strong style="margin-left:8px;font-variant-numeric:tabular-nums;">${formatted}</strong></span>`;
          });
          return [header, ...lines].join('<br/>');
        },
      },
      yAxis: {
        type: 'value',
        min: 0,
        max: maxValue,
        splitNumber: 4,
        axisLabel: {
          color: palette.mutedForeground,
          fontSize: 10,
          formatter: (value: number) => formatCompactNumber(value),
        },
        splitLine: {
          lineStyle: { color: palette.border, type: 'dashed' },
        },
      },
      series: [
        {
          name: t('executionCount'),
          type: 'line',
          smooth: true,
          showSymbol: rows.length === 1,
          symbol: 'circle',
          symbolSize: 6,
          lineStyle: { color: palette.primary, width: 2 },
          itemStyle: { color: palette.primary },
          areaStyle: { color: palette.primary, opacity: 0.12 },
          emphasis: { focus: 'series', scale: true },
          data: executions,
        },
        {
          name: t('executionErrors'),
          type: 'line',
          smooth: true,
          showSymbol: rows.length === 1,
          symbol: 'circle',
          symbolSize: 6,
          lineStyle: { color: palette.destructive, width: 1.75 },
          itemStyle: { color: palette.destructive },
          emphasis: { focus: 'series', scale: true },
          data: failures,
        },
      ],
    };
  }, [locale, palette, rows, t]);

  return (
    <ReactECharts
      option={option}
      notMerge
      lazyUpdate
      style={{ height: 224, width: '100%' }}
    />
  );
}

export function OverviewExecutionPulse({
  hasTargets,
  isPending,
  isError,
  error,
  rows,
  onRetry,
  onNavigateTab,
}: {
  hasTargets: boolean;
  isPending: boolean;
  isError: boolean;
  error: unknown;
  rows: ComputeMetricBucket[];
  onRetry: () => void;
  onNavigateTab: (tab: ComputeDetailTab) => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const locale = useLocale();

  return (
    <section
      aria-labelledby='compute-pulse-heading'
      className='flex min-w-0 flex-col justify-between gap-3 rounded-lg border border-dashed bg-background p-4 xl:col-span-7'
    >
      <div className='flex flex-wrap items-start justify-between gap-2'>
        <div className='min-w-0'>
          <div className='flex flex-wrap items-center gap-2'>
            <Activity
              className='size-4 shrink-0 text-primary'
              aria-hidden='true'
            />
            <h2 id='compute-pulse-heading' className='text-sm font-semibold'>
              {t('overviewMetrics.executionTrend')}
            </h2>
            <span className='text-xs text-muted-foreground'>
              {t('hours', { count: 24 })}
            </span>
          </div>
          <div className='mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground'>
            <span className='inline-flex items-center gap-1.5'>
              <span
                aria-hidden='true'
                className='size-2 rounded-full bg-primary'
              />
              {t('executionCount')}
            </span>
            <span className='inline-flex items-center gap-1.5'>
              <span
                aria-hidden='true'
                className='size-2 rounded-full bg-destructive'
              />
              {t('executionErrors')}
            </span>
          </div>
        </div>
        <div className='flex flex-wrap items-center gap-1'>
          <Button
            type='button'
            variant='ghost'
            size='xs'
            onClick={() => onNavigateTab('logs')}
          >
            <ScrollText data-icon='inline-start' />
            {t('logs')}
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='xs'
            onClick={() => onNavigateTab('metrics')}
          >
            {t('viewMetrics')}
            <ArrowRight data-icon='inline-end' />
          </Button>
        </div>
      </div>

      <div className='flex min-h-56 flex-1 flex-col justify-center'>
        {!hasTargets ? (
          <div className='flex flex-col items-center justify-center gap-2 py-8 text-center'>
            <Activity
              className='size-6 text-muted-foreground/60'
              aria-hidden='true'
            />
            <p className='max-w-xs text-xs text-muted-foreground'>
              {t('overviewMetrics.trendNeedsDeployment')}
            </p>
          </div>
        ) : isPending ? (
          <LoadingState iconSize='sm' className='py-6' />
        ) : isError ? (
          <ErrorInline
            message={getErrorMessage(error, common('loadFailed'))}
            onRetry={onRetry}
          />
        ) : rows.length === 0 ? (
          <div className='flex flex-col items-center justify-center gap-2 py-8 text-center'>
            <Activity
              className='size-6 text-muted-foreground/60'
              aria-hidden='true'
            />
            <p className='text-xs font-medium text-foreground'>
              {t('noExecutions')}
            </p>
            <p className='max-w-xs text-xs text-muted-foreground'>
              {t('overviewMetrics.trendEmptyHint')}
            </p>
          </div>
        ) : (
          <ExecutionPulseChart rows={rows} locale={locale} />
        )}
      </div>
    </section>
  );
}
