'use client';

import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';
import { Activity, ShieldCheck } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useMemo, useState } from 'react';

import { EmptyInline, SectionCard } from '@/components/common';
import {
  escapeChartHtml,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import type {
  NodeFleetRange,
  NodeFleetThresholds,
  NodeFleetTrendPoint,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import { formatBucketTick, formatCompact } from './fleet-utils';

export function FleetTrendCharts({
  trends,
  thresholds,
  range,
}: {
  trends: NodeFleetTrendPoint[];
  thresholds: NodeFleetThresholds;
  range: NodeFleetRange;
}) {
  const t = useTranslations('nodeObservability.charts');
  const palette = useChartThemePalette();
  const [visible, setVisible] = useState({
    rps: true,
    edgeRtt: true,
    originRtt: true,
  });

  const toggleSeries = (key: keyof typeof visible) => {
    setVisible((prev) => {
      const next = { ...prev, [key]: !prev[key] };
      if (!next.rps && !next.edgeRtt && !next.originRtt) return prev;
      return next;
    });
  };

  const labels = useMemo(
    () => trends.map((pt) => formatBucketTick(pt.bucket_started_at, range)),
    [trends, range],
  );
  const hasTraffic = useMemo(
    () =>
      trends.some(
        (pt) =>
          pt.request_count > 0 ||
          pt.avg_tcp_rtt_ms != null ||
          pt.avg_origin_tcp_rtt_ms != null,
      ),
    [trends],
  );

  const trafficOption = useMemo<EChartsOption>(() => {
    const rpsColor = palette.series[0];
    const edgeRttColor = palette.series[1];
    const originRttColor = palette.series[2];

    const series: EChartsOption['series'] = [];
    if (visible.rps) {
      series.push({
        name: t('seriesRps'),
        type: 'line',
        yAxisIndex: 0,
        smooth: true,
        showSymbol: false,
        lineStyle: { width: 2, color: rpsColor },
        itemStyle: { color: rpsColor },
        areaStyle: { opacity: 0.12, color: rpsColor },
        data: trends.map((pt) => Number(pt.rps.toFixed(2))),
      });
    }
    if (visible.edgeRtt) {
      series.push({
        name: t('seriesEdgeRtt'),
        type: 'line',
        yAxisIndex: 1,
        smooth: true,
        showSymbol: false,
        connectNulls: true,
        lineStyle: { width: 2, color: edgeRttColor },
        itemStyle: { color: edgeRttColor },
        data: trends.map((pt) =>
          pt.avg_tcp_rtt_ms == null
            ? null
            : Number(pt.avg_tcp_rtt_ms.toFixed(1)),
        ),
      });
    }
    if (visible.originRtt) {
      series.push({
        name: t('seriesOriginRtt'),
        type: 'line',
        yAxisIndex: 1,
        smooth: true,
        showSymbol: false,
        connectNulls: true,
        lineStyle: { width: 1.6, type: 'dashed', color: originRttColor },
        itemStyle: { color: originRttColor },
        data: trends.map((pt) =>
          pt.avg_origin_tcp_rtt_ms == null
            ? null
            : Number(pt.avg_origin_tcp_rtt_ms.toFixed(1)),
        ),
      });
    }

    return {
      animationDuration: 300,
      grid: { left: 10, right: 10, top: 20, bottom: 26, containLabel: true },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: { color: palette.popoverForeground, fontSize: 12 },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (items.length === 0) return '';
          const header = escapeChartHtml(
            String(
              (items[0] as { axisValueLabel?: string }).axisValueLabel ?? '',
            ),
          );
          const rows = items.map((item) => {
            const row = item as {
              seriesName?: string;
              value?: number | null;
              color?: string;
            };
            const val =
              row.value == null || Number.isNaN(Number(row.value))
                ? '—'
                : row.seriesName === t('seriesRps')
                  ? `${formatCompact(Number(row.value))} req/s`
                  : `${Number(row.value).toFixed(1)} ms`;
            return `<div style="display:flex;justify-content:space-between;gap:14px;line-height:1.6;">
              <span style="display:inline-flex;align-items:center;gap:6px;">
                <span style="width:7px;height:7px;border-radius:9999px;background:${escapeChartHtml(row.color ?? palette.mutedForeground)};"></span>
                <span>${escapeChartHtml(row.seriesName ?? '')}</span>
              </span>
              <strong>${escapeChartHtml(val)}</strong>
            </div>`;
          });
          return [header, ...rows].join('');
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: labels,
        axisLine: { lineStyle: { color: palette.border } },
        axisTick: { show: false },
        axisLabel: { color: palette.mutedForeground, fontSize: 11 },
      },
      yAxis: [
        {
          type: 'value',
          min: 0,
          splitNumber: 4,
          axisLabel: {
            color: palette.mutedForeground,
            fontSize: 11,
            formatter: (v: number) => formatCompact(v),
          },
          splitLine: { lineStyle: { color: palette.border, type: 'dashed' } },
        },
        {
          type: 'value',
          min: 0,
          splitNumber: 4,
          axisLabel: {
            color: palette.mutedForeground,
            fontSize: 11,
            formatter: (v: number) => `${v}ms`,
          },
          splitLine: { show: false },
        },
      ],
      series,
    };
  }, [labels, palette, t, trends, visible]);

  const successOption = useMemo<EChartsOption>(() => {
    const successColor = palette.series[6] ?? palette.series[1];
    const errColor = palette.destructive;
    const slo = thresholds.success_rate_slo_pct;
    const minVal = trends.reduce<number>((acc, pt) => {
      if (pt.success_rate_percent == null) return acc;
      return Math.min(acc, pt.success_rate_percent);
    }, 98.5);
    const yMin = Math.max(0, Math.floor((minVal - 0.5) * 2) / 2);

    return {
      animationDuration: 300,
      grid: { left: 10, right: 10, top: 20, bottom: 26, containLabel: true },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: { color: palette.popoverForeground, fontSize: 12 },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (items.length === 0) return '';
          const idx = (items[0] as { dataIndex?: number }).dataIndex ?? 0;
          const pt = trends[idx];
          const header = escapeChartHtml(labels[idx] ?? '');
          const line = (label: string, val: string, color: string) =>
            `<div style="display:flex;justify-content:space-between;gap:14px;line-height:1.6;">
              <span style="display:inline-flex;align-items:center;gap:6px;">
                <span style="width:7px;height:7px;border-radius:9999px;background:${escapeChartHtml(color)};"></span>
                <span>${escapeChartHtml(label)}</span>
              </span>
              <strong>${escapeChartHtml(val)}</strong>
            </div>`;
          return [
            header,
            line(
              t('seriesSuccess'),
              pt?.success_rate_percent == null
                ? '—'
                : `${pt.success_rate_percent.toFixed(2)}%`,
              successColor,
            ),
            line(
              t('series5xx'),
              pt?.error_5xx_percent == null
                ? '—'
                : `${pt.error_5xx_percent.toFixed(2)}%`,
              errColor,
            ),
            line(
              t('series4xx'),
              pt?.error_4xx_percent == null
                ? '—'
                : `${pt.error_4xx_percent.toFixed(2)}%`,
              palette.series[2],
            ),
          ].join('');
        },
      },
      xAxis: {
        type: 'category',
        data: labels,
        axisLine: { lineStyle: { color: palette.border } },
        axisTick: { show: false },
        axisLabel: { color: palette.mutedForeground, fontSize: 11 },
      },
      yAxis: [
        {
          type: 'value',
          min: yMin,
          max: 100,
          splitNumber: 4,
          axisLabel: {
            color: palette.mutedForeground,
            fontSize: 11,
            formatter: (v: number) => `${v.toFixed(1)}%`,
          },
          splitLine: { lineStyle: { color: palette.border, type: 'dashed' } },
        },
        {
          type: 'value',
          min: 0,
          max: (value) => Math.max(2, Math.ceil(value.max * 2)),
          show: false,
        },
      ],
      series: [
        {
          name: t('series5xx'),
          type: 'bar',
          yAxisIndex: 1,
          barMaxWidth: 10,
          itemStyle: {
            color: errColor,
            opacity: 0.4,
            borderRadius: [2, 2, 0, 0],
          },
          data: trends.map((pt) =>
            pt.error_5xx_percent == null
              ? 0
              : Number(pt.error_5xx_percent.toFixed(2)),
          ),
        },
        {
          name: t('seriesSuccess'),
          type: 'line',
          yAxisIndex: 0,
          smooth: true,
          showSymbol: false,
          connectNulls: true,
          lineStyle: { width: 2, color: successColor },
          itemStyle: { color: successColor },
          markLine: {
            silent: true,
            symbol: 'none',
            lineStyle: { type: 'dashed', color: palette.series[2], width: 1.2 },
            label: {
              formatter: `SLO ${slo.toFixed(1)}%`,
              color: palette.series[2],
              fontSize: 10,
              position: 'insideStartTop',
            },
            data: [{ yAxis: slo }],
          },
          data: trends.map((pt) =>
            pt.success_rate_percent == null
              ? null
              : Number(pt.success_rate_percent.toFixed(2)),
          ),
        },
      ],
    };
  }, [labels, palette, t, thresholds.success_rate_slo_pct, trends]);

  return (
    <section className='grid grid-cols-1 gap-4 xl:grid-cols-12'>
      <SectionCard
        icon={Activity}
        title={t('trafficTitle')}
        description={t('trafficDesc')}
        className='xl:col-span-8'
        action={
          <div className='flex flex-wrap items-center gap-1.5'>
            {(
              [
                { key: 'rps', label: t('seriesRps'), swatch: 'bg-chart-1' },
                {
                  key: 'edgeRtt',
                  label: t('seriesEdgeRtt'),
                  swatch: 'bg-chart-2',
                },
                {
                  key: 'originRtt',
                  label: t('seriesOriginRtt'),
                  swatch:
                    'border-t-2 border-dashed border-chart-3 bg-transparent',
                },
              ] as const
            ).map((item) => (
              <button
                key={item.key}
                type='button'
                data-testid={`legend-toggle-${item.key}`}
                aria-pressed={visible[item.key]}
                onClick={() => toggleSeries(item.key)}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-md border border-dashed px-2 py-0.5 text-xs transition-opacity',
                  visible[item.key]
                    ? 'bg-muted/40 text-foreground opacity-100'
                    : 'bg-transparent text-muted-foreground opacity-45',
                )}
              >
                <span className={cn('h-0.5 w-2.5 shrink-0', item.swatch)} />
                <span>{item.label}</span>
              </button>
            ))}
          </div>
        }
      >
        {hasTraffic ? (
          <ReactECharts
            option={trafficOption}
            notMerge
            lazyUpdate
            style={{ height: 256, width: '100%' }}
          />
        ) : (
          <div className='flex h-[256px] items-center justify-center'>
            <EmptyInline message={t('noSeriesData')} />
          </div>
        )}
      </SectionCard>

      <SectionCard
        icon={ShieldCheck}
        title={t('successTitle')}
        description={t('successDesc', {
          slo: thresholds.success_rate_slo_pct.toFixed(1),
        })}
        className='xl:col-span-4'
      >
        {hasTraffic ? (
          <ReactECharts
            option={successOption}
            notMerge
            lazyUpdate
            style={{ height: 256, width: '100%' }}
          />
        ) : (
          <div className='flex h-[256px] items-center justify-center'>
            <EmptyInline message={t('noSeriesData')} />
          </div>
        )}
      </SectionCard>
    </section>
  );
}
