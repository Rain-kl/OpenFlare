'use client';

import { useTranslations } from 'next-intl';
import { useMemo } from 'react';
import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';

import { cn } from '@/lib/utils';
import { calculateNiceAxisMax, formatCompactNumber } from '@/lib/utils/metrics';

import {
  escapeChartHtml as escapeHtml,
  resolveChartColor,
  useChartThemePalette,
} from './chart-theme';
import { metricTrendBase, MetricTrendPlot } from './metric-trend-chart';

type TrendChartSeries = {
  label: string;
  color?: string;
  fillColor?: string;
  values: (number | null)[];
  variant?: 'line' | 'area';
  valueFormatter?: (value: number) => string;
};

type TrendChartSummaryScope = 'last-point' | 'total' | 'average';

type TrendChartProps = {
  labels: string[];
  series: TrendChartSeries[];
  height?: number;
  yAxisValueFormatter?: (value: number) => string;
  showSummary?: boolean;
  summaryScope?: TrendChartSummaryScope;
  summaryHint?: string;
  compactSummary?: boolean;
  metricStyle?: boolean;
};

type TooltipParam = {
  axisValueLabel?: string;
  color?: string;
  seriesName?: string;
  value?: number | string | Array<number | string>;
};

const defaultFormatter = (value: number) => formatCompactNumber(value);

function resolveSummaryValue(values: number[], scope: TrendChartSummaryScope) {
  if (values.length === 0) {
    return 0;
  }
  if (scope === 'total') {
    return values.reduce((sum, value) => sum + value, 0);
  }
  if (scope === 'average') {
    const sum = values.reduce((acc, value) => acc + value, 0);
    return sum / values.length;
  }
  return values[values.length - 1] ?? 0;
}

export function TrendChart({
  labels,
  series,
  height = 220,
  yAxisValueFormatter,
  showSummary = true,
  summaryScope = 'last-point',
  summaryHint,
  compactSummary = false,
  metricStyle = false,
}: TrendChartProps) {
  const t = useTranslations('dataComponents');
  const palette = useChartThemePalette();
  const hasData = labels.length > 0 && series.length > 0;

  const option = useMemo<EChartsOption>(() => {
    const axisFormatter = yAxisValueFormatter ?? defaultFormatter;
    const maxValue = calculateNiceAxisMax(
      series.flatMap((item) => item.values.filter((value) => value !== null)),
    );
    const base = metricTrendBase(labels, palette);

    return {
      ...base,
      ...(metricStyle
        ? { legend: { ...base.legend, type: 'scroll' } }
        : {
            animationDuration: 500,
            animationEasing: 'cubicOut',
            grid: {
              left: 16,
              right: 16,
              top: 20,
              bottom: 20,
              containLabel: true,
            },
            legend: { show: false },
            xAxis: {
              ...base.xAxis,
              axisLabel: { color: palette.mutedForeground, margin: 14 },
            },
          }),
      tooltip: {
        ...base.tooltip,
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? (params as TooltipParam[]) : [];
          if (items.length === 0) {
            return '';
          }

          const header = escapeHtml(items[0]?.axisValueLabel ?? '');
          const rows = items.map((item) => {
            const matchedSeries = series.find(
              (seriesItem) => seriesItem.label === item.seriesName,
            );
            const formatter =
              matchedSeries?.valueFormatter ??
              yAxisValueFormatter ??
              defaultFormatter;
            const rawValue = Array.isArray(item.value)
              ? item.value[1]
              : item.value;
            const numericValue =
              typeof rawValue === 'number' ? rawValue : Number(rawValue ?? 0);
            const dotColor = escapeHtml(item.color ?? palette.mutedForeground);
            const seriesLabel = escapeHtml(item.seriesName ?? '');
            const formatted =
              rawValue == null || !Number.isFinite(numericValue)
                ? '—'
                : escapeHtml(formatter(numericValue));

            return [
              '<span style="display:inline-flex;align-items:center;gap:8px;">',
              `<span style="display:inline-block;width:8px;height:8px;border-radius:9999px;background:${dotColor};"></span>`,
              `<span>${seriesLabel}</span>`,
              `<strong style="margin-left:8px;">${formatted}</strong>`,
              '</span>',
            ].join('');
          });

          return [header, ...rows].join('<br/>');
        },
      },
      yAxis: {
        type: 'value',
        min: 0,
        max: maxValue,
        splitNumber: 4,
        axisLabel: {
          color: palette.mutedForeground,
          fontSize: metricStyle ? 10 : undefined,
          formatter: (value: number) => axisFormatter(value),
        },
        splitLine: {
          lineStyle: {
            color: palette.border,
            type: 'dashed',
          },
        },
      },
      series: series.map((item, index) => {
        const strokeColor = metricStyle
          ? palette.series[index % palette.series.length]
          : resolveChartColor(item.color ?? '', palette.primary);
        const areaColor = item.fillColor
          ? resolveChartColor(item.fillColor, `${strokeColor}33`)
          : `${strokeColor}33`;
        return {
          name: item.label,
          type: 'line',
          smooth: true,
          showSymbol: item.values.length === 1 || item.values.includes(null),
          symbol: 'circle',
          symbolSize: 8,
          lineStyle: {
            color: strokeColor,
            width: metricStyle ? 2 : 3,
          },
          itemStyle: {
            color: strokeColor,
          },
          areaStyle:
            !metricStyle && item.variant === 'area'
              ? {
                  color: areaColor,
                }
              : undefined,
          emphasis: {
            focus: 'series',
            scale: true,
          },
          data: item.values,
        };
      }),
    };
  }, [labels, metricStyle, palette, series, yAxisValueFormatter]);

  if (metricStyle) {
    return (
      <div className='flex min-w-0 flex-col gap-3'>
        {showSummary && hasData ? (
          <div className='flex flex-wrap items-center gap-x-3 gap-y-1 text-xs font-medium text-muted-foreground tabular-nums'>
            {summaryHint ? <span>{summaryHint}</span> : null}
            {series.map(({ label, values, valueFormatter }) => {
              const value = resolveSummaryValue(
                values.filter((point) => point !== null),
                summaryScope,
              );
              return (
                <span key={label}>
                  {label} {(valueFormatter ?? defaultFormatter)(value)}
                </span>
              );
            })}
          </div>
        ) : null}
        <MetricTrendPlot
          option={option}
          emptyText={t('noTrend')}
          hasData={hasData}
        />
      </div>
    );
  }

  if (!hasData) {
    return (
      <div
        className={cn(
          'mt-auto flex items-center justify-center rounded-xl border border-dashed bg-muted/20 text-sm text-muted-foreground',
          compactSummary ? 'box-content py-4' : 'h-[220px]',
        )}
        style={compactSummary ? { height } : undefined}
      >
        {t('noTrend')}
      </div>
    );
  }

  return (
    <div
      className={cn(
        'flex flex-1 flex-col gap-4',
        compactSummary && '@container',
      )}
    >
      {showSummary ? (
        <div
          className={cn(
            'gap-3',
            compactSummary
              ? 'grid grid-cols-2 @min-[26rem]:grid-cols-4'
              : 'flex flex-wrap',
          )}
        >
          {series.map((item) => {
            const summaryValue = resolveSummaryValue(
              item.values.filter((value) => value !== null),
              summaryScope,
            );
            const formatter = item.valueFormatter ?? defaultFormatter;
            return (
              <div
                key={item.label}
                className={cn(
                  compactSummary
                    ? 'min-w-0'
                    : 'min-w-[140px] rounded-xl border border-dashed bg-card px-4 py-3',
                )}
              >
                <div className='flex items-center gap-2'>
                  <span
                    className='size-2.5 shrink-0 rounded-full'
                    style={{ backgroundColor: item.color }}
                  />
                  <p
                    className={cn(
                      'text-xs text-muted-foreground',
                      compactSummary
                        ? 'wrap-anywhere'
                        : 'tracking-[0.18em] uppercase',
                    )}
                  >
                    {item.label}
                  </p>
                </div>
                <p className='mt-2 text-lg font-semibold'>
                  {formatter(summaryValue)}
                </p>
                {summaryHint ? (
                  <p className='mt-1 text-[10px] text-muted-foreground'>
                    {summaryHint}
                  </p>
                ) : null}
              </div>
            );
          })}
        </div>
      ) : null}

      <div className='mt-auto overflow-hidden rounded-xl border border-dashed p-4'>
        <ReactECharts
          option={option}
          notMerge
          lazyUpdate
          style={{ height, width: '100%' }}
        />
      </div>
    </div>
  );
}
