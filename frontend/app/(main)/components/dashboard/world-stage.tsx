'use client';

import dynamic from 'next/dynamic';
import { useState } from 'react';
import { useTranslations } from 'next-intl';
import {
  Activity,
  ArrowUpDown,
  Clock,
  Gauge,
  Globe2,
  LayoutDashboard,
  Loader2,
  Server,
  ShieldCheck,
  Users,
} from 'lucide-react';

import { EmptyState } from '@/components/common';
import { getFormattingLocale } from '@/i18n/format';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Progress } from '@/components/ui/progress';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import type {
  DashboardCountryLatency,
  DashboardNodeHealth,
  DashboardTraffic,
  DistributionItem,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  DASHBOARD_RANGE_OPTIONS,
  type DashboardRangeHours,
  dashboardRangeKey,
  formatBytes,
  formatCompactNumber,
} from './dashboard-utils';
import { LATENCY_LEGEND, LatencyStageContent } from './latency-stage';
import { StageMetricTile, useViewportVisible } from './stage-shared';

const WorldStageMap = dynamic(
  () => import('./world-stage-map').then((module) => module.WorldStageMap),
  { ssr: false },
);

const LEGEND_ITEMS = [
  { dot: 'bg-primary', key: 'legendSource' },
  { dot: 'bg-emerald-500', key: 'legendHealthy' },
  { dot: 'bg-amber-500', key: 'legendPressure' },
  { dot: 'bg-destructive', key: 'legendUnhealthy' },
] as const;

export function WorldStage({
  traffic,
  nodes,
  sourceCountries,
  countryLatencies,
  hours = 24,
  selectedHours = hours,
  rangeLoading = false,
  onHoursChange,
}: {
  traffic: DashboardTraffic;
  nodes: DashboardNodeHealth[];
  sourceCountries: DistributionItem[];
  countryLatencies: DashboardCountryLatency[];
  hours?: DashboardRangeHours;
  selectedHours?: DashboardRangeHours;
  rangeLoading?: boolean;
  onHoursChange?: (hours: DashboardRangeHours) => void;
}) {
  const td = useTranslations('dashboard');
  const t = useTranslations('dashboard.world');
  const tRange = useTranslations('dashboard.range');
  const tm = useTranslations('dashboard.map');
  const tl = useTranslations('dashboard.latency');
  const rangeKey = dashboardRangeKey(hours);
  const rangeLabel = tRange(rangeKey);
  const shortRangeLabel = tRange(`short.${rangeKey}`);
  const selectedRangeLabel = tRange(dashboardRangeKey(selectedHours));
  const { ref: mapViewportRef, visible: shouldRenderMap } =
    useViewportVisible();
  const [stageMode, setStageMode] = useState<'overview' | 'latency'>(
    'overview',
  );
  const [rankingMode, setRankingMode] = useState<'countries' | 'nodes'>(
    'countries',
  );

  const bytesProvided =
    traffic.bytes_provided ?? (traffic.request_count === 0 ? 0 : undefined);
  const bytesReceived =
    traffic.bytes_received ?? (traffic.request_count === 0 ? 0 : undefined);
  const hasRequests = traffic.request_count > 0;
  const formatRatio = (ratio: number | undefined) => {
    if (ratio === undefined) return '—';
    return ratio.toLocaleString(getFormattingLocale(), {
      style: 'percent',
      maximumFractionDigits: 2,
    });
  };
  const successRatio = hasRequests
    ? Math.max(
        0,
        Math.min(
          1,
          (traffic.request_count - traffic.error_count) / traffic.request_count,
        ),
      )
    : undefined;
  const errorRatio = hasRequests
    ? Math.max(0, Math.min(1, traffic.error_count / traffic.request_count))
    : undefined;
  const headlineMetrics = [
    {
      label: t('requestsRange', { range: shortRangeLabel }),
      value: formatCompactNumber(traffic.request_count),
      hint: t('averageQps', {
        qps: traffic.estimated_qps.toLocaleString(getFormattingLocale(), {
          maximumFractionDigits: 2,
        }),
      }),
      icon: Activity,
    },
    {
      label: t('uniqueIps'),
      value: formatCompactNumber(traffic.unique_visitors),
      hint: t('uniqueIpsHint', { range: rangeLabel }),
      icon: Users,
    },
    {
      label: t('trafficServed'),
      value: formatBytes(bytesProvided),
      hint: t('trafficServedHint', {
        range: rangeLabel,
        received: formatBytes(bytesReceived),
      }),
      icon: ArrowUpDown,
    },
    {
      label: t('requestSuccessRate'),
      value: formatRatio(successRatio),
      hint: hasRequests
        ? t('successRateHint', {
            count: formatCompactNumber(traffic.error_count),
            rate: formatRatio(errorRatio),
          })
        : t('noRequestsHint', { range: rangeLabel }),
      icon: ShieldCheck,
    },
  ] as const;

  const countries = [...sourceCountries]
    .filter((item) => item.key && item.value > 0)
    .sort((a, b) => b.value - a.value)
    .slice(0, 7);
  const maximum = Math.max(1, ...countries.map((item) => item.value));
  const rankedNodes = [...nodes]
    .sort((a, b) => {
      if (b.request_count !== a.request_count) {
        return b.request_count - a.request_count;
      }
      return b.cpu_usage_percent - a.cpu_usage_percent;
    })
    .slice(0, 7);
  const maxNodeRequests = Math.max(
    1,
    ...rankedNodes.map((node) => node.request_count),
  );
  const locale = getFormattingLocale();
  const isLatencyView = stageMode === 'latency';
  const toggleLabel = tl(
    isLatencyView ? 'switchToOverview' : 'switchToLatencyView',
  );
  const legendItems = isLatencyView
    ? LATENCY_LEGEND.map((item) => ({ dot: item.dot, label: tl(item.key) }))
    : LEGEND_ITEMS.map((item) => ({ dot: item.dot, label: t(item.key) }));

  return (
    <Card className='gap-3 overflow-hidden border-dashed shadow-none'>
      <CardHeader className='gap-0'>
        <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-2'>
          <CardTitle className='flex items-center gap-2'>
            {isLatencyView ? (
              <Gauge className='size-5 shrink-0 text-primary' />
            ) : (
              <LayoutDashboard className='size-5 shrink-0 text-primary' />
            )}
            <h1 className='text-2xl font-semibold tracking-tight'>
              {isLatencyView ? tl('title') : td('title')}
            </h1>
          </CardTitle>
          <div className='flex flex-wrap items-center gap-2'>
            <div className='flex flex-wrap items-center gap-x-3 gap-y-1 rounded-full border border-dashed bg-muted/15 px-3 py-1.5'>
              {legendItems.map((item) => (
                <span
                  key={item.label}
                  className='inline-flex items-center gap-1 text-[10px] text-muted-foreground'
                >
                  <span className={cn('size-1.5 rounded-full', item.dot)} />
                  {item.label}
                </span>
              ))}
            </div>
            {onHoursChange ? (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type='button'
                    variant='ghost'
                    size='sm'
                    className='h-7 gap-1.5 rounded-full border border-dashed bg-muted/15 px-2.5 text-xs font-medium text-muted-foreground hover:bg-muted/35 hover:text-foreground'
                    aria-label={tRange('triggerAria', {
                      range: selectedRangeLabel,
                    })}
                    title={tRange('label')}
                  >
                    {rangeLoading ? (
                      <Loader2 className='size-3.5 shrink-0 animate-spin' />
                    ) : (
                      <Clock className='size-3.5 shrink-0' />
                    )}
                    <span>{selectedRangeLabel}</span>
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align='end'>
                  <DropdownMenuLabel className='text-xs text-muted-foreground'>
                    {tRange('label')}
                  </DropdownMenuLabel>
                  <DropdownMenuRadioGroup
                    value={String(selectedHours)}
                    onValueChange={(value) => {
                      const next = Number.parseInt(value, 10);
                      if (next === 24 || next === 72 || next === 168) {
                        onHoursChange(next);
                      }
                    }}
                  >
                    {DASHBOARD_RANGE_OPTIONS.map((option) => (
                      <DropdownMenuRadioItem
                        key={option}
                        value={String(option)}
                        className='text-xs'
                      >
                        {tRange(dashboardRangeKey(option))}
                      </DropdownMenuRadioItem>
                    ))}
                  </DropdownMenuRadioGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            ) : null}
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type='button'
                  variant='ghost'
                  size='icon-sm'
                  className='size-7 shrink-0 rounded-full border border-dashed bg-muted/15 text-muted-foreground hover:bg-muted/35 hover:text-foreground'
                  onClick={() =>
                    setStageMode((prev) =>
                      prev === 'overview' ? 'latency' : 'overview',
                    )
                  }
                  aria-label={toggleLabel}
                >
                  {isLatencyView ? (
                    <LayoutDashboard className='size-3.5' />
                  ) : (
                    <Gauge className='size-3.5' />
                  )}
                </Button>
              </TooltipTrigger>
              <TooltipContent side='bottom'>{toggleLabel}</TooltipContent>
            </Tooltip>
          </div>
        </div>
      </CardHeader>

      <CardContent ref={mapViewportRef} className='flex flex-col gap-4 pt-0'>
        {isLatencyView ? (
          <LatencyStageContent
            countryLatencies={countryLatencies}
            shouldRenderMap={shouldRenderMap}
            hours={hours}
          />
        ) : (
          <>
            <div className='grid grid-cols-2 gap-3 xl:grid-cols-4'>
              {headlineMetrics.map((metric) => (
                <StageMetricTile key={metric.label} {...metric} />
              ))}
            </div>

            <div className='grid gap-4 lg:grid-cols-[minmax(0,1fr)_20rem] lg:items-stretch'>
              <div className='min-w-0 rounded-lg border border-dashed bg-muted/10 p-3'>
                <div className='relative h-[360px] w-full overflow-hidden sm:h-[440px] lg:h-[480px]'>
                  {shouldRenderMap ? (
                    <WorldStageMap
                      nodes={nodes}
                      sourceCountries={sourceCountries}
                      hours={hours}
                    />
                  ) : (
                    <div className='flex h-full items-center justify-center px-4'>
                      <EmptyState
                        title={t('mapPreparing')}
                        description={t('mapPreparingDesc')}
                        iconSize='sm'
                      />
                    </div>
                  )}

                  {shouldRenderMap && nodes.length === 0 ? (
                    <div className='pointer-events-none absolute inset-x-3 bottom-2 z-10'>
                      <p className='text-center text-xs text-muted-foreground'>
                        {t('noNodesOverlay')}
                      </p>
                    </div>
                  ) : null}
                </div>
              </div>

              <aside
                className='flex min-w-0 flex-col rounded-lg border border-dashed bg-muted/10 p-4'
                aria-label={
                  rankingMode === 'countries'
                    ? tm('sourceRanking')
                    : tm('nodeLoadRanking')
                }
              >
                <div className='flex items-center justify-between gap-2'>
                  <h3 className='truncate text-sm font-medium'>
                    {rankingMode === 'countries'
                      ? tm('sourceRanking')
                      : tm('nodeLoadRanking')}
                  </h3>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    className='size-7 shrink-0 text-muted-foreground hover:bg-transparent hover:text-foreground'
                    onClick={() =>
                      setRankingMode((prev) =>
                        prev === 'countries' ? 'nodes' : 'countries',
                      )
                    }
                    aria-label={tm(
                      rankingMode === 'countries'
                        ? 'switchToNodeRanking'
                        : 'switchToCountryRanking',
                    )}
                    title={tm(
                      rankingMode === 'countries'
                        ? 'switchToNodeRanking'
                        : 'switchToCountryRanking',
                    )}
                  >
                    {rankingMode === 'countries' ? (
                      <Server className='size-4' />
                    ) : (
                      <Globe2 className='size-4' />
                    )}
                  </Button>
                </div>

                {rankingMode === 'countries' ? (
                  countries.length ? (
                    <ol className='flex flex-1 flex-col justify-center gap-5 py-6'>
                      {countries.map((country) => (
                        <li
                          key={country.key}
                          className='flex min-w-0 flex-col gap-2'
                        >
                          <div className='flex items-center justify-between gap-3 text-sm'>
                            <span
                              className='min-w-0 truncate'
                              title={country.key}
                            >
                              {country.key}
                            </span>
                            <span className='shrink-0 font-semibold tabular-nums'>
                              {country.value.toLocaleString(locale)}
                            </span>
                          </div>
                          <Progress
                            value={(country.value / maximum) * 100}
                            aria-label={country.key}
                            className='h-1'
                          />
                        </li>
                      ))}
                    </ol>
                  ) : (
                    <EmptyState
                      title={tm('noSources')}
                      icon={Globe2}
                      iconSize='sm'
                      className='min-h-48 flex-1 px-2'
                    />
                  )
                ) : rankedNodes.length ? (
                  <ol className='flex flex-1 flex-col justify-center gap-4 py-4'>
                    {rankedNodes.map((node) => {
                      const displayName = node.name || node.node_id;
                      return (
                        <li
                          key={node.node_id}
                          className='flex min-w-0 flex-col gap-1.5'
                        >
                          <div className='flex items-center justify-between gap-2 text-sm'>
                            <span
                              className='min-w-0 truncate'
                              title={displayName}
                            >
                              {displayName}
                            </span>
                            <span className='shrink-0 font-semibold tabular-nums'>
                              {tm('nodeRequestsCount', {
                                count:
                                  node.request_count.toLocaleString(locale),
                              })}
                            </span>
                          </div>
                          <div className='flex items-center justify-between gap-2 text-[11px] text-muted-foreground'>
                            <span className='truncate'>
                              {tm('nodeLoadMeta', {
                                cpu: Math.round(node.cpu_usage_percent),
                                memory: Math.round(node.memory_usage_percent),
                              })}
                            </span>
                          </div>
                          <Progress
                            value={(node.request_count / maxNodeRequests) * 100}
                            aria-label={displayName}
                            className='h-1'
                          />
                        </li>
                      );
                    })}
                  </ol>
                ) : (
                  <EmptyState
                    title={tm('noNodes')}
                    icon={Server}
                    iconSize='sm'
                    className='min-h-48 flex-1 px-2'
                  />
                )}
              </aside>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
