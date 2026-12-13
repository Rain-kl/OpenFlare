'use client';

import { useMemo } from 'react';
import { useTranslations } from 'next-intl';
import { Cell, Pie, PieChart } from 'recharts';

import { useChartThemePalette } from '@/components/data/chart-theme';
import { RankCard } from '@/components/data/rank-card';
import { RankChart } from '@/components/data/rank-chart';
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
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart';
import type {
  DashboardDistributions,
  DistributionItem,
  TrafficDistributions,
} from '@/lib/services/openflare';

import { formatCompactNumber } from './dashboard-utils';

function toRankItems(items: DistributionItem[]) {
  return items.map((item) => ({
    label: item.key,
    value: item.value,
  }));
}

export function SourceDistributionChart({
  items,
}: {
  items: TrafficDistributions['source_countries'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>
          {t('sourceTitle')}
        </CardTitle>
        <CardDescription className='text-xs'>{t('sourceDesc')}</CardDescription>
      </CardHeader>
      <CardContent>
        <RankChart
          items={toRankItems(items)}
          color='#38bdf8'
          emptyMessage={t('sourceEmpty')}
        />
      </CardContent>
    </Card>
  );
}

export function StatusCodeDistributionChart({
  items,
}: {
  items: TrafficDistributions['status_codes'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>
          {t('statusTitle')}
        </CardTitle>
        <CardDescription className='text-xs'>{t('statusDesc')}</CardDescription>
      </CardHeader>
      <CardContent>
        <RankChart
          items={toRankItems(items).map((item) => ({
            ...item,
            label: t('httpLabel', { code: item.label }),
          }))}
          color='#f59e0b'
          emptyMessage={t('statusEmpty')}
        />
      </CardContent>
    </Card>
  );
}

export function TopDomainChart({
  items,
}: {
  items: TrafficDistributions['top_domains'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader>
        <CardTitle className='text-sm font-semibold'>
          {t('domainTitle')}
        </CardTitle>
        <CardDescription className='text-xs'>{t('domainDesc')}</CardDescription>
      </CardHeader>
      <CardContent>
        <RankChart
          items={toRankItems(items)}
          color='#34d399'
          emptyMessage={t('domainEmpty')}
        />
      </CardContent>
    </Card>
  );
}

export function DeviceTypeDistributionChart({
  items,
}: {
  items: DashboardDistributions['device_types'];
}) {
  const t = useTranslations('dashboard.distributions');
  const { series: colors } = useChartThemePalette();
  const chartData = useMemo(
    () =>
      items.map((item, index) => ({
        id: `item_${index}`,
        name: item.key,
        value: item.value,
        fill: colors[index % colors.length],
      })),
    [colors, items],
  );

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
          {t('deviceTitle')}
        </CardTitle>
        <CardDescription className='text-xs text-muted-foreground'>
          {t('deviceDesc')}
        </CardDescription>
      </CardHeader>
      <CardContent className='pt-0'>
        {chartData.length === 0 ? (
          <div className='flex h-[320px] items-center justify-center rounded-md border border-dashed bg-muted/20 text-sm text-muted-foreground'>
            {t('deviceEmpty')}
          </div>
        ) : (
          <ChartContainer
            config={chartConfig}
            className='mx-auto h-[320px] w-full'
          >
            <PieChart>
              <Pie
                data={chartData}
                dataKey='value'
                nameKey='name'
                cx='50%'
                cy='46%'
                innerRadius={50}
                outerRadius={80}
                paddingAngle={2}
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
                    formatter={(value, name) => (
                      <>
                        <span className='text-muted-foreground'>{name}</span>
                        <span className='ml-auto font-mono font-medium tabular-nums text-foreground'>
                          {formatCompactNumber(Number(value ?? 0))}
                        </span>
                      </>
                    )}
                  />
                }
              />
              <ChartLegend
                content={
                  <ChartLegendContent
                    nameKey='id'
                    className='flex-wrap justify-center gap-x-4 gap-y-1 pt-2 text-[11px]'
                  />
                }
              />
            </PieChart>
          </ChartContainer>
        )}
      </CardContent>
    </Card>
  );
}

export function TopPathDistributionChart({
  items,
}: {
  items: DashboardDistributions['top_paths'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <RankCard
      title={t('topPathsTitle')}
      description={t('topPathsDesc')}
      items={toRankItems(items)}
    />
  );
}

export function TopBrowserDistributionChart({
  items,
}: {
  items: DashboardDistributions['top_browsers'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <RankCard
      title={t('topBrowsersTitle')}
      description={t('topBrowsersDesc')}
      items={toRankItems(items)}
    />
  );
}

export function TopOperatingSystemDistributionChart({
  items,
}: {
  items: DashboardDistributions['top_operating_systems'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <RankCard
      title={t('topOsTitle')}
      description={t('topOsDesc')}
      items={toRankItems(items)}
    />
  );
}

export function TopUserAgentDistributionChart({
  items,
}: {
  items: DashboardDistributions['top_user_agents'];
}) {
  const t = useTranslations('dashboard.distributions');
  return (
    <RankCard
      title={t('topUaTitle')}
      description={t('topUaDesc')}
      items={toRankItems(items)}
    />
  );
}
