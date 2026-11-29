'use client';

import { format } from 'date-fns';
import type { EChartsOption } from 'echarts';
import type { EChartsType } from 'echarts/core';
import ReactECharts from 'echarts-for-react';
import { Clock } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { type ReactNode, useCallback, useMemo, useRef } from 'react';

import { ErrorInline } from '@/components/common';
import {
  escapeChartHtml,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { getFormattingLocale } from '@/i18n/format';
import type { AccessLogOverview } from '@/lib/services/openflare';
import { calculateNiceAxisMax, formatCompactNumber } from '@/lib/utils/metrics';

import {
  formatOverviewTrendLabel,
  type RateLimitRangeHours,
} from '../../access-logs/components/access-log-utils';

const DEFAULT_BUCKET_SECONDS = 180;
const RPS_COLOR = '#38bdf8';
const VISITS_COLOR = '#a78bfa';

function formatAxisTime(value: string, hours: number) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return '—\n—';
  }
  const month = `${date.getMonth() + 1}`.padStart(2, '0');
  const day = `${date.getDate()}`.padStart(2, '0');
  const hour = `${date.getHours()}`.padStart(2, '0');
  const minute = `${date.getMinutes()}`.padStart(2, '0');
  if (hours <= 24) {
    return `${hour}:${minute}\n`;
  }
  return `${month}-${day}\n${hour}:${minute}`;
}

function formatRps(value: number) {
  if (!Number.isFinite(value)) return '—';
  if (value >= 100) return formatCompactNumber(value);
  return value.toLocaleString(getFormattingLocale(), {
    maximumFractionDigits: 2,
    minimumFractionDigits: 0,
  });
}

function peakOf(values: number[], startPercent = 0, endPercent = 100) {
  if (values.length === 0) return 0;
  const last = values.length - 1;
  const startIdx = Math.max(
    0,
    Math.min(last, Math.floor((startPercent / 100) * last)),
  );
  const endIdx = Math.max(
    startIdx,
    Math.min(last, Math.ceil((endPercent / 100) * last)),
  );
  let peak = 0;
  for (let i = startIdx; i <= endIdx; i += 1) {
    const value = values[i];
    if (Number.isFinite(value) && value > peak) {
      peak = value;
    }
  }
  return peak;
}

function rpsAxisMax(values: number[], startPercent = 0, endPercent = 100) {
  const peak = peakOf(values, startPercent, endPercent);
  return peak > 0 ? peak * 1.5 : 1;
}

function visitAxisMax(values: number[], startPercent = 0, endPercent = 100) {
  if (values.length === 0) {
    return calculateNiceAxisMax([]);
  }
  const last = values.length - 1;
  const startIdx = Math.max(
    0,
    Math.min(last, Math.floor((startPercent / 100) * last)),
  );
  const endIdx = Math.max(
    startIdx,
    Math.min(last, Math.ceil((endPercent / 100) * last)),
  );
  return calculateNiceAxisMax(values.slice(startIdx, endIdx + 1));
}

function clampPercent(value: number) {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, value));
}

function readZoomPercent(
  params: {
    start?: number;
    end?: number;
    startValue?: number | string;
    endValue?: number | string;
    batch?: Array<{
      start?: number;
      end?: number;
      startValue?: number | string;
      endValue?: number | string;
    }>;
  },
  dataLength: number,
  chart?: EChartsType,
): { start: number; end: number } {
  const source = params.batch?.[0] ?? params;
  if (
    typeof source.start === 'number' &&
    Number.isFinite(source.start) &&
    typeof source.end === 'number' &&
    Number.isFinite(source.end)
  ) {
    const start = clampPercent(source.start);
    const end = clampPercent(source.end);
    return { start: Math.min(start, end), end: Math.max(start, end) };
  }

  const startValue =
    typeof source.startValue === 'number' ? source.startValue : undefined;
  const endValue =
    typeof source.endValue === 'number' ? source.endValue : undefined;
  if (startValue !== undefined && endValue !== undefined && dataLength > 1) {
    const last = dataLength - 1;
    const start = clampPercent((startValue / last) * 100);
    const end = clampPercent((endValue / last) * 100);
    return { start: Math.min(start, end), end: Math.max(start, end) };
  }

  const option = chart?.getOption() as
    | {
        dataZoom?: Array<{ start?: number; end?: number }>;
      }
    | undefined;
  const zoom = option?.dataZoom?.[0];
  if (
    typeof zoom?.start === 'number' &&
    typeof zoom?.end === 'number' &&
    Number.isFinite(zoom.start) &&
    Number.isFinite(zoom.end)
  ) {
    const start = clampPercent(zoom.start);
    const end = clampPercent(zoom.end);
    return { start: Math.min(start, end), end: Math.max(start, end) };
  }

  return { start: 0, end: 100 };
}

type RatePressureChartProps = {
  data?: AccessLogOverview;
  hours: RateLimitRangeHours;
  loading?: boolean;
  error?: Error | null;
  onRetry?: () => void;
  toolbar?: ReactNode;
};

export function RatePressureChart({
  data,
  hours,
  loading = false,
  error = null,
  onRetry,
  toolbar,
}: RatePressureChartProps) {
  const t = useTranslations('rateLimits.chart');
  const tRate = useTranslations('rateLimits');
  const palette = useChartThemePalette();
  const requestRateLabel = t('requestRate');
  const uniqueVisitorsLabel = t('uniqueVisitors');
  const chartRef = useRef<InstanceType<typeof ReactECharts> | null>(null);

  const bucketSeconds =
    (data?.bucket_minutes && data.bucket_minutes > 0
      ? data.bucket_minutes
      : 3) * 60 || DEFAULT_BUCKET_SECONDS;

  const rangeLabel = useMemo(() => {
    const end = data?.generated_at ? new Date(data.generated_at) : new Date();
    const start = new Date(end.getTime() - hours * 3600 * 1000);
    if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
      return '—';
    }
    return `${format(start, 'yyyy-MM-dd HH:mm:ss')} — ${format(end, 'yyyy-MM-dd HH:mm:ss')}`;
  }, [data?.generated_at, hours]);

  const chartModel = useMemo(() => {
    const requests = data?.trends.requests ?? [];
    const visits = data?.trends.visits ?? [];
    const length = Math.max(requests.length, visits.length);
    const labels: string[] = [];
    const rpsValues: number[] = [];
    const visitValues: number[] = [];
    const rawTimes: string[] = [];

    for (let i = 0; i < length; i += 1) {
      const req = requests[i];
      const visit = visits[i];
      const time = req?.bucket_started_at ?? visit?.bucket_started_at ?? '';
      rawTimes.push(time);
      labels.push(formatAxisTime(time, hours));
      rpsValues.push((req?.value ?? 0) / bucketSeconds);
      visitValues.push(visit?.value ?? 0);
    }

    return { labels, rpsValues, visitValues, rawTimes };
  }, [bucketSeconds, data?.trends.requests, data?.trends.visits, hours]);

  const applyVisibleAxisMax = useCallback(
    (startPercent: number, endPercent: number) => {
      const instance = chartRef.current?.getEchartsInstance?.() as
        | EChartsType
        | undefined;
      if (!instance) return;
      instance.setOption(
        {
          yAxis: [
            { max: rpsAxisMax(chartModel.rpsValues, startPercent, endPercent) },
            {
              max: visitAxisMax(
                chartModel.visitValues,
                startPercent,
                endPercent,
              ),
            },
          ],
        },
        { lazyUpdate: true },
      );
    },
    [chartModel.rpsValues, chartModel.visitValues],
  );

  const onChartEvents = useMemo(
    () => ({
      datazoom: (params: {
        start?: number;
        end?: number;
        startValue?: number | string;
        endValue?: number | string;
        batch?: Array<{
          start?: number;
          end?: number;
          startValue?: number | string;
          endValue?: number | string;
        }>;
      }) => {
        const instance = chartRef.current?.getEchartsInstance?.() as
          | EChartsType
          | undefined;
        const { start, end } = readZoomPercent(
          params,
          chartModel.rpsValues.length,
          instance,
        );
        applyVisibleAxisMax(start, end);
      },
    }),
    [applyVisibleAxisMax, chartModel.rpsValues.length],
  );

  const option = useMemo<EChartsOption>(() => {
    const rpsMax = rpsAxisMax(chartModel.rpsValues);
    const visitMax = visitAxisMax(chartModel.visitValues);

    return {
      animationDuration: 500,
      animationEasing: 'cubicOut',
      grid: {
        left: 16,
        right: 16,
        top: 48,
        bottom: 72,
        containLabel: true,
      },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: {
          color: palette.popoverForeground,
          fontSize: 12,
        },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (items.length === 0) return '';
          const first = items[0] as {
            dataIndex?: number;
            axisValueLabel?: string;
          };
          const index =
            typeof first.dataIndex === 'number' ? first.dataIndex : 0;
          const rawTime = chartModel.rawTimes[index] ?? '';
          const header = escapeChartHtml(
            rawTime
              ? formatOverviewTrendLabel(rawTime, hours)
              : (first.axisValueLabel ?? ''),
          );
          const rows = items.map((item) => {
            const row = item as {
              seriesName?: string;
              color?: string;
              value?: number | string;
            };
            const numeric =
              typeof row.value === 'number'
                ? row.value
                : Number(row.value ?? 0);
            const isRps = row.seriesName === requestRateLabel;
            const formatted = escapeChartHtml(
              isRps
                ? `${formatRps(numeric)} req/s`
                : formatCompactNumber(numeric),
            );
            const markerColor = escapeChartHtml(
              row.color ?? palette.mutedForeground,
            );
            const seriesName = escapeChartHtml(row.seriesName ?? '');
            return [
              '<span style="display:inline-flex;align-items:center;gap:8px;">',
              `<span style="display:inline-block;width:8px;height:8px;border-radius:9999px;background:${markerColor};"></span>`,
              `<span>${seriesName}</span>`,
              `<strong style="margin-left:8px;">${formatted}</strong>`,
              '</span>',
            ].join('');
          });
          return [header, ...rows].join('<br/>');
        },
      },
      legend: {
        show: true,
        top: 8,
        right: 80,
        itemWidth: 10,
        itemHeight: 10,
        icon: 'circle',
        textStyle: {
          color: palette.mutedForeground,
          fontSize: 12,
        },
        data: [requestRateLabel, uniqueVisitorsLabel],
      },
      graphic: [
        {
          type: 'text',
          left: 16,
          top: 12,
          style: {
            text: 'RPS',
            fill: palette.mutedForeground,
            fontSize: 12,
          },
        },
        {
          type: 'text',
          right: 16,
          top: 12,
          style: {
            text: t('visitorsPerBucket'),
            fill: palette.mutedForeground,
            fontSize: 12,
          },
        },
      ],
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: chartModel.labels,
        axisLine: {
          lineStyle: {
            color: palette.border,
          },
        },
        axisTick: {
          show: false,
        },
        axisLabel: {
          color: palette.mutedForeground,
          margin: 14,
          lineHeight: 16,
        },
      },
      yAxis: [
        {
          type: 'value',
          min: 0,
          max: rpsMax,
          splitNumber: 4,
          axisLabel: {
            color: palette.mutedForeground,
            formatter: (value: number) => formatRps(value),
          },
          splitLine: {
            lineStyle: {
              color: palette.border,
              type: 'dashed',
            },
          },
        },
        {
          type: 'value',
          min: 0,
          max: visitMax,
          splitNumber: 4,
          axisLabel: {
            color: palette.mutedForeground,
            formatter: (value: number) => formatCompactNumber(value),
          },
          splitLine: {
            show: false,
          },
        },
      ],
      dataZoom: [
        {
          type: 'slider',
          height: 28,
          bottom: 8,
          borderColor: palette.border,
          backgroundColor: 'rgba(148, 163, 184, 0.06)',
          fillerColor: 'rgba(56, 189, 248, 0.12)',
          handleStyle: {
            color: palette.mutedForeground,
          },
          textStyle: {
            color: palette.mutedForeground,
            fontSize: 10,
          },
          dataBackground: {
            lineStyle: {
              color: RPS_COLOR,
              width: 1,
            },
            areaStyle: {
              color: `${RPS_COLOR}33`,
            },
          },
          filterMode: 'none',
        },
        {
          type: 'inside',
          filterMode: 'none',
        },
      ],
      series: [
        {
          name: requestRateLabel,
          type: 'line',
          yAxisIndex: 0,
          smooth: true,
          showSymbol: false,
          symbol: 'circle',
          symbolSize: 8,
          lineStyle: {
            color: RPS_COLOR,
            width: 2.5,
          },
          itemStyle: {
            color: RPS_COLOR,
          },
          areaStyle: {
            color: `${RPS_COLOR}33`,
          },
          data: chartModel.rpsValues,
        },
        {
          name: uniqueVisitorsLabel,
          type: 'line',
          yAxisIndex: 1,
          smooth: true,
          showSymbol: false,
          symbol: 'circle',
          symbolSize: 8,
          lineStyle: {
            color: VISITS_COLOR,
            width: 2,
          },
          itemStyle: {
            color: VISITS_COLOR,
          },
          areaStyle: {
            color: `${VISITS_COLOR}22`,
          },
          data: chartModel.visitValues,
        },
      ],
    };
  }, [chartModel, hours, palette, requestRateLabel, uniqueVisitorsLabel, t]);

  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between pb-2'>
        <div className='flex flex-col gap-1'>
          <CardTitle className='text-sm font-semibold'>{t('title')}</CardTitle>
          <div className='flex items-center gap-1.5 text-xs text-muted-foreground font-mono'>
            <Clock className='size-3.5 shrink-0' />
            <span className='break-all'>{rangeLabel}</span>
          </div>
        </div>
        {toolbar ? (
          <div className='flex flex-wrap items-center gap-2 sm:shrink-0'>
            {toolbar}
          </div>
        ) : null}
      </CardHeader>
      <CardContent className='pt-0'>
        {loading ? (
          <Skeleton className='h-[360px] w-full' />
        ) : error ? (
          <div className='flex h-[360px] items-center justify-center rounded-md border border-dashed bg-muted/10 px-4'>
            <ErrorInline
              message={error.message || tRate('loadFailed')}
              onRetry={onRetry}
              className='justify-center'
            />
          </div>
        ) : chartModel.labels.length === 0 ? (
          <div className='flex h-[360px] items-center justify-center rounded-md border border-dashed bg-muted/20 text-sm text-muted-foreground'>
            {t('empty')}
          </div>
        ) : (
          <ReactECharts
            ref={chartRef}
            option={option}
            notMerge
            lazyUpdate
            onEvents={onChartEvents}
            style={{ height: 360, width: '100%' }}
          />
        )}
      </CardContent>
    </Card>
  );
}
