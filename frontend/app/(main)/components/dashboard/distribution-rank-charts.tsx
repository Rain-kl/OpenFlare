'use client';

import { useMemo } from 'react';
import { useTranslations } from 'next-intl';
import { Cell, Pie, PieChart } from 'recharts';

import {
  type ChartThemePalette,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import { RankCard } from '@/components/data/rank-card';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import {
  type ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart';
import { getFormattingLocale } from '@/i18n/format';
import type {
  DashboardDistributions,
  DistributionItem,
  TrafficDistributions,
} from '@/lib/services/openflare';

import {
  type DashboardRangeHours,
  dashboardRangeKey,
  formatCompactNumber,
} from './dashboard-utils';

function toRankItems(items: DistributionItem[]) {
  return items.map((item) => ({
    label: item.key,
    value: item.value,
  }));
}

function formatSharePercent(ratio: number) {
  if (ratio <= 0) {
    return (0).toLocaleString(getFormattingLocale(), {
      style: 'percent',
      maximumFractionDigits: 1,
    });
  }
  if (ratio < 0.0005) {
    return '<0.1%';
  }
  return ratio.toLocaleString(getFormattingLocale(), {
    style: 'percent',
    maximumFractionDigits: 1,
  });
}

function formatDonutTotal(total: number) {
  if (total >= 10000) {
    return new Intl.NumberFormat(getFormattingLocale(), {
      notation: 'compact',
      maximumFractionDigits: 1,
    }).format(total);
  }
  return formatCompactNumber(total);
}

function DonutDistributionCard({
  title,
  description,
  items,
  emptyMessage,
  totalLabel,
  formatLabel,
  resolveColor,
}: {
  title: string;
  description: string;
  items: DistributionItem[];
  emptyMessage: string;
  totalLabel: string;
  formatLabel?: (key: string) => string;
  resolveColor?: (
    item: DistributionItem,
    index: number,
    palette: ChartThemePalette,
  ) => string;
}) {
  const palette = useChartThemePalette();
  const { chartData, total } = useMemo(() => {
    const sorted = [...items]
      .filter((item) => item.key && item.value > 0)
      .sort((a, b) => b.value - a.value);
    const sum = sorted.reduce((acc, item) => acc + item.value, 0);
    return {
      total: sum,
      chartData: sorted.map((item, index) => ({
        id: `item_${index}`,
        name: formatLabel ? formatLabel(item.key) : item.key,
        value: item.value,
        share: sum > 0 ? item.value / sum : 0,
        fill: resolveColor
          ? resolveColor(item, index, palette)
          : palette.series[index % palette.series.length],
      })),
    };
  }, [formatLabel, items, palette, resolveColor]);

  const chartConfig = useMemo(() => {
    const config: ChartConfig = {};
    for (const item of chartData) {
      config[item.id] = {
        label: item.name,
        color: item.fill,
      };
    }
    return config;
  }, [chartData]);

  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader className='pb-3'>
        <CardTitle className='text-sm font-semibold text-foreground'>
          {title}
        </CardTitle>
        <CardDescription className='text-xs text-muted-foreground'>
          {description}
        </CardDescription>
      </CardHeader>
      <CardContent className='pt-0'>
        {chartData.length === 0 ? (
          <div className='flex h-[228px] items-center justify-center rounded-md border border-dashed bg-muted/20 text-sm text-muted-foreground'>
            {emptyMessage}
          </div>
        ) : (
          <div className='grid items-center gap-4 sm:grid-cols-[200px_minmax(0,1fr)] sm:gap-6'>
            <div className='relative mx-auto h-[228px] w-[200px] shrink-0'>
              <ChartContainer
                config={chartConfig}
                className='aspect-auto h-full w-full'
              >
                <PieChart>
                  <Pie
                    data={chartData}
                    dataKey='value'
                    nameKey='name'
                    cx='50%'
                    cy='50%'
                    innerRadius={56}
                    outerRadius={84}
                    paddingAngle={chartData.length > 1 ? 2 : 0}
                    cornerRadius={3}
                    strokeWidth={0}
                  >
                    {chartData.map((entry) => (
                      <Cell key={entry.id} fill={entry.fill} />
                    ))}
                  </Pie>
                  <ChartTooltip
                    cursor={false}
                    content={
                      <ChartTooltipContent
                        hideLabel
                        formatter={(value, name) => {
                          const numeric = Number(value ?? 0);
                          const share = total > 0 ? numeric / total : 0;
                          return (
                            <>
                              <span className='text-muted-foreground'>
                                {name}
                              </span>
                              <span className='ml-auto font-mono font-medium tabular-nums text-foreground'>
                                {formatCompactNumber(numeric)} (
                                {formatSharePercent(share)})
                              </span>
                            </>
                          );
                        }}
                      />
                    }
                  />
                </PieChart>
              </ChartContainer>
              <div className='pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-6 text-center'>
                <span className='text-xl font-semibold tabular-nums tracking-tight text-foreground'>
                  {formatDonutTotal(total)}
                </span>
                <span className='text-[11px] text-muted-foreground'>
                  {totalLabel}
                </span>
              </div>
            </div>

            <ul className='flex max-h-[228px] min-w-0 flex-col gap-1 overflow-y-auto pr-1 hide-scrollbar'>
              {chartData.map((entry) => (
                <li
                  key={entry.id}
                  className='flex items-center justify-between gap-3 rounded-md px-1.5 py-1 text-xs'
                >
                  <div className='flex min-w-0 items-center gap-2'>
                    <span
                      className='size-2 shrink-0 rounded-full'
                      style={{ backgroundColor: entry.fill }}
                    />
                    <span
                      className='truncate text-foreground/90'
                      title={entry.name}
                    >
                      {entry.name}
                    </span>
                  </div>
                  <div className='flex shrink-0 items-center gap-2.5 font-mono tabular-nums'>
                    <span className='text-muted-foreground'>
                      {formatCompactNumber(entry.value)}
                    </span>
                    <span className='min-w-[3.25rem] text-right font-semibold text-foreground'>
                      {formatSharePercent(entry.share)}
                    </span>
                  </div>
                </li>
              ))}
            </ul>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export function StatusCodeDistributionChart({
  items,
  hours = 24,
}: {
  items: TrafficDistributions['status_codes'];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.distributions');
  const tRange = useTranslations('dashboard.range');
  const rangeLabel = tRange(dashboardRangeKey(hours));
  return (
    <DonutDistributionCard
      title={t('statusTitle')}
      description={t('statusDesc', { range: rangeLabel })}
      items={items}
      emptyMessage={t('statusEmpty')}
      totalLabel={t('totalLabel')}
      formatLabel={(code) => t('httpLabel', { code })}
      resolveColor={(item, index, palette) =>
        /^5/.test(item.key.trim())
          ? palette.destructive
          : palette.series[index % palette.series.length]
      }
    />
  );
}

export function OperatingSystemDistributionChart({
  items,
  hours = 24,
}: {
  items: DashboardDistributions['top_operating_systems'];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.distributions');
  const tRange = useTranslations('dashboard.range');
  const rangeLabel = tRange(dashboardRangeKey(hours));
  return (
    <DonutDistributionCard
      title={t('osTitle')}
      description={t('osDesc', { range: rangeLabel })}
      items={items}
      emptyMessage={t('osEmpty')}
      totalLabel={t('totalLabel')}
    />
  );
}

export function TopDomainChart({
  items,
}: {
  items: TrafficDistributions['top_domains'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <RankCard
      title={t('domainTitle')}
      description={t('domainDesc')}
      items={toRankItems(items)}
    />
  );
}

export function TopPathDistributionChart({
  items,
  hours = 24,
}: {
  items: DashboardDistributions['top_paths'];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.distributions');
  const tRange = useTranslations('dashboard.range');
  const rangeLabel = tRange(dashboardRangeKey(hours));
  return (
    <RankCard
      title={t('topPathsTitle')}
      description={t('topPathsDesc', { range: rangeLabel })}
      items={toRankItems(items)}
    />
  );
}

export function TopBrowserDistributionChart({
  items,
  hours = 24,
}: {
  items: DashboardDistributions['top_browsers'];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.distributions');
  const tRange = useTranslations('dashboard.range');
  const rangeLabel = tRange(dashboardRangeKey(hours));
  return (
    <RankCard
      title={t('topBrowsersTitle')}
      description={t('topBrowsersDesc', { range: rangeLabel })}
      items={toRankItems(items)}
    />
  );
}

export function TopUserAgentDistributionChart({
  items,
  hours = 24,
}: {
  items: DashboardDistributions['top_user_agents'];
  hours?: DashboardRangeHours;
}) {
  const t = useTranslations('dashboard.distributions');
  const tRange = useTranslations('dashboard.range');
  const rangeLabel = tRange(dashboardRangeKey(hours));
  return (
    <RankCard
      title={t('topUaTitle')}
      description={t('topUaDesc', { range: rangeLabel })}
      items={toRankItems(items)}
    />
  );
}
