'use client';

import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from 'recharts';
import { ShieldPlus } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  IPGroupQuickAddBody,
  LoadingStateWithBorder,
} from '@/components/common';
import { RankChart } from '@/components/data/rank-chart';
import { Button } from '@/components/ui/button';
import {
  ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group';
import {
  AccessLogService,
  type DistributionItem,
} from '@/lib/services/openflare';
import { formatBytes, formatCompactNumber } from '@/lib/utils/metrics';

import {
  formatOverviewRangeHint,
  formatOverviewTrendLabel,
  OVERVIEW_RANGE_OPTIONS,
  type OverviewRangeHours,
} from './access-log-utils';

function useTrendChartConfig() {
  const t = useTranslations('accessLogs');
  return {
    requests: { label: t('ip.requests'), color: 'var(--primary)' },
  } satisfies ChartConfig;
}

function resolveBucketMinutes(hours: number) {
  if (hours <= 24) return 30;
  return 60;
}

function toRankItems(items: DistributionItem[] | undefined) {
  return (items ?? []).map((item) => ({
    label: item.key,
    value: item.value,
  }));
}

/** Clamp analysis/trend window to API limits (1–720 hours). */
function clampAnalysisHours(hours: number): number {
  if (!Number.isFinite(hours) || hours <= 0) return 24;
  return Math.min(720, Math.max(1, Math.round(hours)));
}

function isOverviewPreset(hours: number): hours is OverviewRangeHours {
  return hours === 24 || hours === 168 || hours === 360 || hours === 720;
}

function MetricCard({ label, value }: { label: string; value: string }) {
  return (
    <div className='rounded-lg border border-dashed px-3 py-2.5'>
      <p className='text-[10px] uppercase tracking-wider text-muted-foreground'>
        {label}
      </p>
      <p className='mt-1 text-lg font-semibold tracking-tight'>{value}</p>
    </div>
  );
}

function MiniRankCard({
  title,
  items,
  color,
}: {
  title: string;
  items: { label: string; value: number }[];
  color: string;
}) {
  const t = useTranslations('accessLogs.analysis');
  return (
    <div className='rounded-lg border border-dashed p-3'>
      <p className='mb-2 text-sm font-medium'>{title}</p>
      <RankChart
        items={items}
        color={color}
        className='!h-[220px]'
        emptyMessage={t('emptySeries', { title })}
      />
    </div>
  );
}

function AddToIPGroupPanel({
  ip,
  open,
  onClose,
}: {
  ip: string;
  open: boolean;
  onClose: () => void;
}) {
  const t = useTranslations('accessLogs.analysis');
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          onClose();
        }
      }}
    >
      <DialogContent className='max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('joinTitle')}</DialogTitle>
          <DialogDescription>
            {t('targetIp')}
            <span className='font-mono text-foreground'>{ip}</span>
          </DialogDescription>
        </DialogHeader>

        <IPGroupQuickAddBody key={ip} ip={ip} enabled={open} />

        <DialogFooter>
          <Button variant='outline' onClick={onClose}>
            {t('close')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function IpAnalysisPanel({
  ip,
  enabled,
  initialHours = 24,
}: {
  ip: string;
  enabled: boolean;
  /**
   * Exact analysis window in hours (1–720), aligned with list filter duration.
   * Remount with key={ip} when switching IPs so this re-initializes.
   */
  initialHours?: number;
}) {
  const uiText = useTranslations('runtime');

  const t = useTranslations('accessLogs');
  const trendChartConfig = useTrendChartConfig();
  const [ipGroupOpen, setIpGroupOpen] = useState(false);
  const [rangeHours, setRangeHours] = useState(() =>
    clampAnalysisHours(initialHours),
  );

  const bucketMinutes = resolveBucketMinutes(rangeHours);
  const rangeHint = isOverviewPreset(rangeHours)
    ? formatOverviewRangeHint(rangeHours, (key, values) => t(key, values))
    : t('analysis.recentHours', { hours: rangeHours });

  const trendQuery = useQuery({
    queryKey: [
      'openflare',
      'access-logs',
      'ip-trend',
      ip,
      rangeHours,
      bucketMinutes,
    ],
    queryFn: () =>
      AccessLogService.getIPTrend({
        remote_addr: ip,
        hours: rangeHours,
        bucket_minutes: bucketMinutes,
      }),
    enabled: enabled && ip !== '',
  });

  const analysisQuery = useQuery({
    queryKey: ['openflare', 'access-logs', 'ip-analysis', ip, rangeHours],
    queryFn: () =>
      AccessLogService.getIPAnalysis({
        remote_addr: ip,
        hours: rangeHours,
      }),
    enabled: enabled && ip !== '',
  });

  const trendChartData = useMemo(() => {
    return (trendQuery.data?.points ?? []).map((point) => ({
      label: formatOverviewTrendLabel(point.bucket_started_at, rangeHours),
      requests: point.request_count,
    }));
  }, [rangeHours, trendQuery.data?.points]);

  const analysis = analysisQuery.data;
  const isLoadingIP = trendQuery.isLoading || analysisQuery.isLoading;
  const isFetchingIP = trendQuery.isFetching || analysisQuery.isFetching;

  if (!ip) {
    return <EmptyStateWithBorder description={t('analysis.invalidIp')} />;
  }

  return (
    <>
      <div className='space-y-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <Button
            size='sm'
            variant='outline'
            onClick={() => setIpGroupOpen(true)}
          >
            <ShieldPlus className='mr-1 size-3.5' />
            {t('analysis.addToGroup')}
          </Button>
          <ToggleGroup
            type='single'
            value={isOverviewPreset(rangeHours) ? String(rangeHours) : ''}
            onValueChange={(value) => {
              if (!value) return;
              setRangeHours(clampAnalysisHours(Number.parseInt(value, 10)));
            }}
            variant='outline'
            size='sm'
          >
            {OVERVIEW_RANGE_OPTIONS.map((option) => (
              <ToggleGroupItem
                key={option.value}
                value={String(option.value)}
                className='px-2.5 text-xs'
              >
                {t(option.labelKey)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </div>

        {isLoadingIP ? (
          <LoadingStateWithBorder title={t('analysis.loading')} />
        ) : (
          <div className='space-y-4'>
            {analysisQuery.isError ? (
              <ErrorInline
                message={
                  analysisQuery.error instanceof Error
                    ? analysisQuery.error.message
                    : t('analysis.loadFailed')
                }
                onRetry={() => void analysisQuery.refetch()}
              />
            ) : analysis ? (
              <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
                <MetricCard
                  label={t('analysis.totalRequests')}
                  value={formatCompactNumber(analysis.summary.total_requests)}
                />
                <MetricCard
                  label={t('analysis.errors')}
                  value={formatCompactNumber(analysis.summary.error_count)}
                />
                <MetricCard
                  label={t('analysis.bandwidth')}
                  value={formatBytes(analysis.summary.bandwidth_served)}
                />
                <MetricCard
                  label={t('analysis.received')}
                  value={formatBytes(analysis.summary.bytes_received)}
                />
                <MetricCard
                  label={t('analysis.uniqueHosts')}
                  value={formatCompactNumber(analysis.summary.unique_hosts)}
                />
                <MetricCard
                  label={t('analysis.uniquePaths')}
                  value={formatCompactNumber(analysis.summary.unique_paths)}
                />
              </div>
            ) : null}

            <div className='space-y-3 rounded-lg border border-dashed p-4'>
              <div className='flex items-center justify-between gap-2'>
                <div>
                  <p className='text-sm font-medium'>{t('analysis.trend')}</p>
                  <p className='text-xs text-muted-foreground'>
                    {t('analysis.trendMeta', {
                      ip,
                      range: rangeHint,
                      minutes: bucketMinutes,
                    })}
                  </p>
                </div>
                <Button
                  size='sm'
                  variant='ghost'
                  disabled={isFetchingIP}
                  onClick={() => {
                    void trendQuery.refetch();
                    void analysisQuery.refetch();
                  }}
                >
                  {t('analysis.refresh')}
                </Button>
              </div>

              {trendQuery.isError ? (
                <ErrorInline
                  message={
                    trendQuery.error instanceof Error
                      ? trendQuery.error.message
                      : t('analysis.trendFailed')
                  }
                  onRetry={() => void trendQuery.refetch()}
                />
              ) : trendChartData.every((point) => point.requests === 0) ? (
                <EmptyStateWithBorder
                  description={t('analysis.trendEmpty', { range: rangeHint })}
                />
              ) : (
                <ChartContainer
                  config={trendChartConfig}
                  className='h-56 w-full'
                >
                  <AreaChart data={trendChartData}>
                    <CartesianGrid vertical={false} />
                    <XAxis
                      dataKey='label'
                      tickLine={false}
                      axisLine={false}
                      fontSize={10}
                      minTickGap={24}
                    />
                    <YAxis
                      tickLine={false}
                      axisLine={false}
                      fontSize={10}
                      width={40}
                      tickFormatter={(value) =>
                        formatCompactNumber(Number(value))
                      }
                    />
                    <ChartTooltip content={<ChartTooltipContent />} />
                    <Area
                      type='monotone'
                      dataKey='requests'
                      stroke='var(--color-requests)'
                      fill='var(--color-requests)'
                      fillOpacity={0.2}
                    />
                  </AreaChart>
                </ChartContainer>
              )}
            </div>

            {analysis ? (
              <div className='grid gap-3 md:grid-cols-2'>
                <MiniRankCard
                  title={uiText('ui_topPaths')}
                  color='#a78bfa'
                  items={toRankItems(analysis.top_paths)}
                />
                <MiniRankCard
                  title={uiText('ui_topHosts')}
                  color='#34d399'
                  items={toRankItems(analysis.top_hosts)}
                />
                <MiniRankCard
                  title={uiText('ui_statusCodes')}
                  color='#f59e0b'
                  items={toRankItems(analysis.status_codes)}
                />
                <MiniRankCard
                  title={uiText('ui_topUserAgents')}
                  color='#818cf8'
                  items={toRankItems(analysis.top_user_agents)}
                />
                <MiniRankCard
                  title={uiText('ui_deviceTypes')}
                  color='#38bdf8'
                  items={toRankItems(analysis.device_types)}
                />
                <MiniRankCard
                  title={uiText('ui_topBrowsers')}
                  color='#22c55e'
                  items={toRankItems(analysis.top_browsers)}
                />
              </div>
            ) : null}
          </div>
        )}
      </div>

      <AddToIPGroupPanel
        ip={ip}
        open={ipGroupOpen}
        onClose={() => setIpGroupOpen(false)}
      />
    </>
  );
}
