'use client';

import Link from 'next/link';
import type { EChartsOption } from 'echarts';
import ReactECharts from 'echarts-for-react';
import { ArrowUpRight } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useMemo, useState } from 'react';

import {
  EmptyInline,
  ErrorInline,
  KeyValueGrid,
  LoadingStateWithBorder,
  StatusBadge,
} from '@/components/common';
import {
  escapeChartHtml,
  useChartThemePalette,
} from '@/components/data/chart-theme';
import { Button } from '@/components/ui/button';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import {
  type NodeFleetRange,
  type NodeFleetRow,
  type NodeObservability,
  NodeService,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  formatBytes,
  formatBytesPerSecond,
  formatRelativeTime,
  getHealthEventLabel,
  getHealthEventMessage,
  isWSConnectedLastSeen,
} from '../../components/node-utils';
import {
  buildNodeAccessLogsHref,
  fleetRangeToHours,
  formatBucketTick,
  formatCompact,
  formatLatencyMs,
  formatNumber,
  formatPercentValue,
  getFleetHealthTone,
} from './fleet-utils';

export function NodeObserveSheet({
  node,
  range,
  generatedAt,
  live,
  onClose,
}: {
  node: NodeFleetRow | null;
  range: NodeFleetRange;
  generatedAt?: string;
  live: boolean;
  onClose: () => void;
}) {
  const t = useTranslations('nodeObservability.sheet');
  const tt = useTranslations('nodeObservability.table');
  const tn = useTranslations('nodes');
  const palette = useChartThemePalette();
  const [detail, setDetail] = useState<NodeObservability | null>(null);
  const [failed, setFailed] = useState(false);
  const [streamTick, setStreamTick] = useState(0);

  const nodeId = node?.id ?? null;

  useEffect(() => {
    if (nodeId == null) {
      setDetail(null);
      setFailed(false);
      return;
    }
    const queryOptions = {
      hours: fleetRangeToHours(range),
      realtime: range === '1h',
      limit: 120,
    };
    if (!live) {
      let cancelled = false;
      void NodeService.getObservability(nodeId, queryOptions)
        .then((data) => {
          if (!cancelled) {
            setDetail(data);
            setFailed(false);
          }
        })
        .catch(() => {
          if (!cancelled) setFailed(true);
        });
      return () => {
        cancelled = true;
      };
    }

    let unsubscribe: (() => void) | undefined;
    const syncVisibility = () => {
      if (document.hidden) {
        unsubscribe?.();
        unsubscribe = undefined;
      } else {
        unsubscribe ??= NodeService.subscribeNodeObservability(
          nodeId,
          queryOptions,
          {
            onData: (data) => {
              setDetail(data);
              setFailed(false);
            },
            onError: (reconnecting) => {
              if (!reconnecting) {
                setFailed(true);
              }
            },
          },
        );
      }
    };
    syncVisibility();
    document.addEventListener('visibilitychange', syncVisibility);
    return () => {
      document.removeEventListener('visibilitychange', syncVisibility);
      unsubscribe?.();
    };
  }, [live, nodeId, range, streamTick]);

  const snapshots = useMemo(() => {
    const raw = detail?.metric_snapshots ?? [];
    return [...raw].sort(
      (a, b) =>
        new Date(a.captured_at).getTime() - new Date(b.captured_at).getTime(),
    );
  }, [detail?.metric_snapshots]);

  const latestSnap = snapshots.at(-1) ?? null;
  const trafficSeries = useMemo(
    () => detail?.trends?.traffic_24h ?? [],
    [detail?.trends?.traffic_24h],
  );

  const trafficOption = useMemo<EChartsOption>(() => {
    const labels = trafficSeries.map((pt) =>
      formatBucketTick(pt.bucket_started_at, range),
    );
    return {
      animationDuration: 220,
      grid: { left: 8, right: 8, top: 14, bottom: 22, containLabel: true },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: { color: palette.popoverForeground, fontSize: 12 },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (items.length === 0) return '';
          const head = escapeChartHtml(
            String(
              (items[0] as { axisValueLabel?: string }).axisValueLabel ?? '',
            ),
          );
          const rows = items.map((it) => {
            const r = it as {
              seriesName?: string;
              value?: number;
              color?: string;
            };
            return `<div style="display:flex;justify-content:space-between;gap:12px;"><span>${escapeChartHtml(r.seriesName ?? '')}</span><strong>${escapeChartHtml(String(r.value ?? 0))}</strong></div>`;
          });
          return [head, ...rows].join('');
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
      yAxis: [
        {
          type: 'value',
          min: 0,
          splitNumber: 3,
          axisLabel: { color: palette.mutedForeground, fontSize: 10 },
          splitLine: { lineStyle: { color: palette.border, type: 'dashed' } },
        },
        {
          type: 'value',
          min: 0,
          splitNumber: 3,
          show: false,
        },
      ],
      series: [
        {
          name: t('seriesRequests'),
          type: 'line',
          yAxisIndex: 0,
          smooth: true,
          showSymbol: false,
          lineStyle: { width: 1.8, color: palette.series[0] },
          itemStyle: { color: palette.series[0] },
          areaStyle: { opacity: 0.12, color: palette.series[0] },
          data: trafficSeries.map((pt) => pt.request_count),
        },
        {
          name: t('seriesErrors'),
          type: 'bar',
          yAxisIndex: 1,
          barMaxWidth: 8,
          itemStyle: { color: palette.destructive, opacity: 0.55 },
          data: trafficSeries.map((pt) => pt.status_5xx_count),
        },
      ],
    };
  }, [palette, range, t, trafficSeries]);

  const resourceOption = useMemo<EChartsOption>(() => {
    const labels = snapshots.map((s) => formatBucketTick(s.captured_at, range));
    return {
      animationDuration: 220,
      grid: { left: 8, right: 8, top: 14, bottom: 22, containLabel: true },
      tooltip: {
        trigger: 'axis',
        backgroundColor: palette.popover,
        borderColor: palette.border,
        borderWidth: 1,
        textStyle: { color: palette.popoverForeground, fontSize: 12 },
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
          name: t('seriesCpu'),
          type: 'line',
          smooth: true,
          showSymbol: false,
          lineStyle: { width: 1.8, color: palette.series[0] },
          itemStyle: { color: palette.series[0] },
          data: snapshots.map((s) => Number(s.cpu_usage_percent.toFixed(1))),
        },
        {
          name: t('seriesMem'),
          type: 'line',
          smooth: true,
          showSymbol: false,
          lineStyle: { width: 1.8, color: palette.series[1] },
          itemStyle: { color: palette.series[1] },
          data: snapshots.map((s) =>
            s.memory_total_bytes > 0
              ? Number(
                  ((s.memory_used_bytes / s.memory_total_bytes) * 100).toFixed(
                    1,
                  ),
                )
              : 0,
          ),
        },
        {
          name: '90%',
          type: 'line',
          symbol: 'none',
          silent: true,
          data: [],
          markLine: {
            silent: true,
            symbol: 'none',
            label: { show: false },
            data: [
              {
                yAxis: 90,
                lineStyle: {
                  color: palette.destructive,
                  type: 'dashed',
                  width: 1,
                },
              },
            ],
          },
        },
      ],
    };
  }, [palette, range, snapshots, t]);

  const allEvents = detail?.health_events ?? [];
  const activeEvents = allEvents.filter((ev) => ev.status === 'active');
  const has5xxErrors = (node?.status_5xx_count ?? 0) > 0;
  const logsHref = node
    ? buildNodeAccessLogsHref(node.node_id, range, {
        generatedAt,
        statusClass: has5xxErrors ? '5xx' : undefined,
      })
    : '/access-logs';

  return (
    <Sheet open={node != null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent
        data-testid='node-observe-sheet'
        side='right'
        className='flex w-full flex-col gap-0 p-0 sm:max-w-xl'
      >
        {node ? (
          <>
            <SheetHeader className='border-b border-dashed px-5 py-4'>
              <div className='flex flex-wrap items-center gap-2 pr-6'>
                <SheetTitle className='text-base font-semibold'>
                  {node.name}
                </SheetTitle>
                <StatusBadge dot tone={getFleetHealthTone(node.health_state)}>
                  {tt(`healthStates.${node.health_state}`)}
                </StatusBadge>
              </div>
              <SheetDescription className='font-mono text-xs'>
                {node.ip}
                {node.geo_name ? ` · ${node.geo_name}` : ''}
                {node.current_version ? ` · ${node.current_version}` : ''}
              </SheetDescription>
            </SheetHeader>

            <div className='flex flex-1 flex-col gap-4 overflow-y-auto px-5 py-4'>
              <div className='grid grid-cols-2 overflow-hidden rounded-lg border border-dashed bg-card sm:grid-cols-4'>
                <div className='border-b border-r border-dashed p-3 sm:border-b-0'>
                  <div className='text-xs text-muted-foreground'>
                    {t('uptimeLabel', { range })}
                  </div>
                  <div
                    className={cn(
                      'mt-0.5 text-base font-semibold tabular-nums',
                      node.uptime_percent != null &&
                        node.uptime_percent < 99 &&
                        'text-destructive',
                    )}
                  >
                    {formatPercentValue(node.uptime_percent)}
                  </div>
                </div>
                <div className='border-b border-dashed p-3 sm:border-r sm:border-b-0'>
                  <div className='text-xs text-muted-foreground'>
                    {t('successLabel')}
                  </div>
                  <div
                    className={cn(
                      'mt-0.5 text-base font-semibold tabular-nums',
                      node.success_rate_percent != null &&
                        node.success_rate_percent < 99
                        ? 'text-destructive'
                        : 'text-success',
                    )}
                  >
                    {formatPercentValue(node.success_rate_percent)}
                  </div>
                </div>
                <div className='border-r border-dashed p-3'>
                  <div className='text-xs text-muted-foreground'>
                    {t('rpsLabel')}
                  </div>
                  <div className='mt-0.5 font-mono text-base font-semibold tabular-nums'>
                    {formatCompact(node.current_rps)}
                  </div>
                </div>
                <div className='p-3'>
                  <div className='text-xs text-muted-foreground'>
                    {t('latencyLabel')}
                  </div>
                  <div className='mt-0.5 font-mono text-base font-semibold tabular-nums'>
                    {formatLatencyMs(node.avg_tcp_rtt_ms)}
                  </div>
                  <div className='mt-0.5 font-mono text-xs text-muted-foreground tabular-nums'>
                    {t('originRttInline', {
                      value: formatLatencyMs(node.avg_origin_tcp_rtt_ms),
                    })}
                  </div>
                </div>
              </div>

              {failed && !detail ? (
                <ErrorInline
                  message={t('error')}
                  onRetry={() => {
                    setFailed(false);
                    setStreamTick((v) => v + 1);
                  }}
                />
              ) : !detail ? (
                <LoadingStateWithBorder
                  title={t('loading')}
                  className='py-10'
                />
              ) : (
                <>
                  {failed ? (
                    <ErrorInline
                      message={t('error')}
                      onRetry={() => {
                        setFailed(false);
                        setStreamTick((v) => v + 1);
                      }}
                    />
                  ) : null}

                  <div className='rounded-lg border border-dashed bg-card p-3.5'>
                    <div className='mb-2 flex items-center justify-between gap-2 text-xs font-semibold'>
                      <span>{t('trafficTitle')}</span>
                      <Button
                        variant={has5xxErrors ? 'dashed' : 'ghost'}
                        size='xs'
                        className={cn(
                          'font-normal',
                          has5xxErrors &&
                            'text-destructive hover:text-destructive',
                        )}
                        asChild
                      >
                        <Link
                          href={logsHref}
                          data-testid={
                            has5xxErrors
                              ? 'node-observe-5xx-logs-link'
                              : 'node-observe-access-logs-link'
                          }
                        >
                          {has5xxErrors
                            ? t('view5xxLogs', {
                                count: formatNumber(node.status_5xx_count),
                              })
                            : t('viewRequestLogs')}
                          <ArrowUpRight aria-hidden='true' className='size-3' />
                        </Link>
                      </Button>
                    </div>
                    {trafficSeries.length > 0 ? (
                      <ReactECharts
                        option={trafficOption}
                        notMerge
                        lazyUpdate
                        style={{ height: 156, width: '100%' }}
                      />
                    ) : (
                      <EmptyInline
                        message={t('noChartData')}
                        className='py-6'
                      />
                    )}
                  </div>

                  <div className='rounded-lg border border-dashed bg-card p-3.5'>
                    <div className='mb-2 flex items-center justify-between gap-2 text-xs font-semibold'>
                      <span>{t('resourceTitle')}</span>
                      {latestSnap ? (
                        <span className='font-mono font-normal text-muted-foreground tabular-nums'>
                          {t('loadLabel')} {(latestSnap.load1 ?? 0).toFixed(2)}{' '}
                          · {(latestSnap.load5 ?? 0).toFixed(2)} ·{' '}
                          {(latestSnap.load15 ?? 0).toFixed(2)}
                        </span>
                      ) : null}
                    </div>
                    {snapshots.length > 0 ? (
                      <ReactECharts
                        option={resourceOption}
                        notMerge
                        lazyUpdate
                        style={{ height: 150, width: '100%' }}
                      />
                    ) : (
                      <EmptyInline
                        message={t('noChartData')}
                        className='py-6'
                      />
                    )}
                  </div>

                  <div className='rounded-lg border border-dashed bg-card p-3.5'>
                    <div className='mb-2.5 text-xs font-semibold'>
                      {t('snapshotTitle')}
                    </div>
                    <KeyValueGrid
                      columns={2}
                      compact
                      dashed={false}
                      items={[
                        {
                          label: t('cpuLabel'),
                          mono: true,
                          value: `${formatPercentValue(node.cpu_usage_percent, 1)}${detail.profile?.cpu_cores ? ` (${detail.profile.cpu_cores} vCPU)` : ''}`,
                        },
                        {
                          label: t('memoryLabel'),
                          mono: true,
                          value: latestSnap
                            ? `${formatBytes(latestSnap.memory_used_bytes)} / ${formatBytes(latestSnap.memory_total_bytes || detail.profile?.total_memory_bytes || 0)}`
                            : formatPercentValue(node.memory_usage_percent, 1),
                        },
                        {
                          label: t('diskLabel'),
                          mono: true,
                          value: latestSnap
                            ? `${formatBytes(latestSnap.storage_used_bytes)} / ${formatBytes(latestSnap.storage_total_bytes || detail.profile?.total_disk_bytes || 0)}`
                            : formatPercentValue(node.storage_usage_percent, 1),
                        },
                        {
                          label: t('connectionsLabel'),
                          mono: true,
                          value: `TCP ${node.tcp_connections ?? 0} · UDP ${node.udp_connections ?? 0}`,
                        },
                        {
                          label: t('networkLabel'),
                          mono: true,
                          value: `↓ ${node.net_in == null ? '—' : formatBytesPerSecond(node.net_in)} · ↑ ${node.net_out == null ? '—' : formatBytesPerSecond(node.net_out)}`,
                        },
                        {
                          label: t('controlLabel'),
                          mono: true,
                          value: `${
                            isWSConnectedLastSeen(node.last_seen_at)
                              ? tt('wsConnected')
                              : node.last_seen_at
                                ? formatRelativeTime(node.last_seen_at, tn)
                                : '—'
                          }${node.current_version ? ` · ${node.current_version}` : ''}`,
                        },
                      ]}
                    />
                  </div>

                  <div className='rounded-lg border border-dashed bg-card p-3.5'>
                    <div className='mb-2.5 flex items-center justify-between gap-2 text-xs font-semibold'>
                      <span>
                        {t('alertsTitle', { count: activeEvents.length })}
                      </span>
                      {allEvents.length > 0 ? (
                        <Button
                          variant='ghost'
                          size='xs'
                          className='font-normal text-muted-foreground hover:text-foreground'
                          asChild
                        >
                          <Link
                            href={`/nodes/detail?id=${node.id}&tab=proxy#health-events`}
                            data-testid='node-observe-manage-events-link'
                          >
                            {t('manageEvents', { count: allEvents.length })}
                            <ArrowUpRight
                              aria-hidden='true'
                              className='size-3'
                            />
                          </Link>
                        </Button>
                      ) : null}
                    </div>
                    {activeEvents.length === 0 ? (
                      <p className='text-xs text-muted-foreground'>
                        {t('noAlerts')}
                      </p>
                    ) : (
                      <div className='flex flex-col gap-2'>
                        {activeEvents.slice(0, 8).map((ev, idx) => {
                          const tone =
                            ev.severity === 'critical'
                              ? 'destructive'
                              : ev.severity === 'warning'
                                ? 'warning'
                                : 'info';
                          return (
                            <div
                              key={`${ev.event_type}-${ev.reported_at}-${idx}`}
                              className='flex flex-col gap-1 rounded-md border border-dashed bg-muted/20 p-2.5 text-xs'
                            >
                              <div className='flex flex-wrap items-center justify-between gap-2'>
                                <span className='font-medium text-foreground'>
                                  {getHealthEventLabel(ev, tn)}
                                </span>
                                <StatusBadge tone={tone}>
                                  {t('statusActive')}
                                </StatusBadge>
                              </div>
                              <p className='wrap-anywhere text-muted-foreground'>
                                {getHealthEventMessage(ev, tn)}
                              </p>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                </>
              )}
            </div>

            <SheetFooter className='flex-row items-center justify-between gap-2 border-t border-dashed bg-card px-5 py-3'>
              <span className='text-xs text-muted-foreground'>
                {live ? t('hint') : t('hintPaused')}
              </span>
              <div className='flex items-center gap-2'>
                <Button size='sm' asChild>
                  <Link href={`/nodes/detail?id=${node.id}`}>
                    {t('openDetail')}
                  </Link>
                </Button>
              </div>
            </SheetFooter>
          </>
        ) : null}
      </SheetContent>
    </Sheet>
  );
}
