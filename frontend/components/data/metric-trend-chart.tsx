'use client';

import type { ReactNode } from 'react';
import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';

import type { ChartThemePalette } from '@/components/data/chart-theme';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';

export function metricTrendBase(labels: string[], palette: ChartThemePalette) {
  return {
    animationDuration: 350,
    grid: { left: 10, right: 12, top: 14, bottom: 24, containLabel: true },
    tooltip: {
      trigger: 'axis' as const,
      backgroundColor: palette.popover,
      borderColor: palette.border,
      borderWidth: 1,
      textStyle: { color: palette.popoverForeground, fontSize: 12 },
    },
    xAxis: {
      type: 'category' as const,
      boundaryGap: false,
      data: labels,
      axisLine: { lineStyle: { color: palette.border } },
      axisTick: { show: false },
      axisLabel: { color: palette.mutedForeground, fontSize: 10 },
    },
    legend: {
      bottom: 0,
      itemWidth: 10,
      itemHeight: 6,
      textStyle: { color: palette.mutedForeground, fontSize: 11 },
    },
  } satisfies EChartsOption;
}

export function MetricTrendCard({
  title,
  description,
  readout,
  option,
  emptyText,
  hasData,
}: {
  title: string;
  description?: string;
  readout: ReactNode;
  option: EChartsOption;
  emptyText: string;
  hasData: boolean;
}) {
  return (
    <Card>
      <CardHeader className='flex-row items-center justify-between space-y-0 pb-2'>
        <div className='min-w-0'>
          <CardTitle className='text-sm font-semibold'>{title}</CardTitle>
          {description ? (
            <CardDescription className='mt-1 text-xs'>
              {description}
            </CardDescription>
          ) : null}
        </div>
        <div className='text-xs font-medium tabular-nums text-muted-foreground'>
          {readout}
        </div>
      </CardHeader>
      <CardContent className='pt-1'>
        <MetricTrendPlot
          option={option}
          emptyText={emptyText}
          hasData={hasData}
        />
      </CardContent>
    </Card>
  );
}

export function MetricTrendPlot({
  option,
  emptyText,
  hasData,
}: {
  option: EChartsOption;
  emptyText: string;
  hasData: boolean;
}) {
  return hasData ? (
    <ReactECharts
      option={option}
      notMerge
      lazyUpdate
      style={{ height: 192, width: '100%' }}
    />
  ) : (
    <div className='flex h-48 items-center justify-center rounded-lg border border-dashed text-xs text-muted-foreground'>
      {emptyText}
    </div>
  );
}
