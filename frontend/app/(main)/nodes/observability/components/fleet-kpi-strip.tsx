'use client';

import { useTranslations } from 'next-intl';

import { StatusBadge } from '@/components/common';
import type {
  NodeFleetRange,
  NodeFleetSummary,
  NodeFleetThresholds,
  NodeFleetTrendPoint,
  NodeFleetUptimeSegment,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  buildSparklinePolyline,
  formatCompact,
  formatNumber,
  formatPercentValue,
  getUptimeSegmentClass,
} from './fleet-utils';

function MiniSparkline({
  values,
  strokeClass,
  fillClass,
}: {
  values: Array<number | null | undefined>;
  strokeClass: string;
  fillClass: string;
}) {
  const geom = buildSparklinePolyline(values, 100, 22);
  if (!geom) {
    return (
      <div className='h-[22px] w-full rounded-sm bg-muted/40' aria-hidden />
    );
  }
  return (
    <svg
      className='block h-[22px] w-full'
      viewBox='0 0 100 22'
      preserveAspectRatio='none'
      aria-hidden='true'
    >
      <polygon points={geom.area} className={fillClass} />
      <polyline
        points={geom.line}
        fill='none'
        className={strokeClass}
        strokeWidth='1.6'
        strokeLinejoin='round'
        strokeLinecap='round'
      />
    </svg>
  );
}

export function FleetKpiStrip({
  summary,
  trends,
  thresholds,
  range,
  onSelectResourceAlerts,
}: {
  summary: NodeFleetSummary;
  trends: NodeFleetTrendPoint[];
  thresholds: NodeFleetThresholds;
  range: NodeFleetRange;
  onSelectResourceAlerts: () => void;
}) {
  const t = useTranslations('nodeObservability');
  const uptime = summary.uptime_percent;
  const success = summary.success_rate_percent;
  const avgEdgeRtt = summary.avg_tcp_rtt_ms;
  const avgOriginRtt = summary.avg_origin_tcp_rtt_ms;
  const latencyWarnMs = thresholds.latency_warning_ms;
  const hasLatencySample = avgEdgeRtt != null || avgOriginRtt != null;
  const isLatencyHigh =
    (avgEdgeRtt != null && avgEdgeRtt > latencyWarnMs) ||
    (avgOriginRtt != null && avgOriginRtt > latencyWarnMs);
  const slo = thresholds.success_rate_slo_pct;

  const uptimeSegments: NodeFleetUptimeSegment[] = trends
    .slice(-24)
    .map((pt) => {
      if (pt.tracked_nodes === 0) return 'untracked';
      if (pt.has_offline) return 'offline';
      if (pt.has_warning) return 'warning';
      return 'online';
    });

  const segmentLabel = (seg: NodeFleetUptimeSegment) => {
    switch (seg) {
      case 'online':
        return t('table.segmentOnline');
      case 'warning':
        return t('table.segmentWarning');
      case 'offline':
        return t('table.segmentOffline');
      case 'quarantined':
        return t('table.segmentQuarantined');
      default:
        return t('table.segmentUntracked');
    }
  };

  return (
    <section
      data-testid='fleet-kpi-strip'
      aria-label={t('title')}
      className='grid grid-cols-1 overflow-hidden rounded-xl border border-dashed bg-card sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5'
    >
      {/* Uptime */}
      <div className='flex min-w-0 flex-col justify-between gap-2 border-b border-dashed p-4 sm:border-r xl:border-b-0'>
        <div className='flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground'>
          <span>{t('kpi.uptimeTitle')}</span>
          <StatusBadge
            tone={
              uptime == null
                ? 'neutral'
                : uptime < 99
                  ? 'destructive'
                  : uptime < 99.8
                    ? 'warning'
                    : 'success'
            }
          >
            {t('kpi.onlineRatio', {
              online: summary.online_nodes,
              total: summary.total_nodes,
            })}
          </StatusBadge>
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span
            data-testid='kpi-uptime-value'
            className={cn(
              'text-2xl font-semibold tracking-tight tabular-nums',
              uptime != null && uptime < 99 && 'text-destructive',
            )}
          >
            {formatPercentValue(uptime)}
          </span>
          <span
            className={cn(
              'text-xs font-medium tabular-nums',
              summary.offline_nodes > 0 ? 'text-destructive' : 'text-success',
            )}
          >
            {summary.offline_nodes > 0
              ? t('kpi.offlineCount', { count: summary.offline_nodes })
              : t('kpi.noOffline')}
          </span>
        </div>
        <div className='flex h-3 items-center gap-0.5' aria-hidden='true'>
          {uptimeSegments.map((seg, idx) => (
            <span
              key={`${trends[idx]?.bucket_started_at ?? idx}-${idx}`}
              title={segmentLabel(seg)}
              className={cn(
                'h-full min-w-[3px] flex-1 rounded-[2px]',
                getUptimeSegmentClass(seg),
              )}
            />
          ))}
        </div>
        <div className='flex items-center justify-between gap-2 text-xs text-muted-foreground'>
          <span className='truncate'>
            {t('kpi.uptimeSub', { range: t(`rangeLabels.${range}`) })}
          </span>
          <span className='shrink-0 tabular-nums'>
            {summary.quarantined_nodes > 0
              ? t('kpi.quarantinedCount', { count: summary.quarantined_nodes })
              : t('kpi.noQuarantined')}
          </span>
        </div>
      </div>

      {/* Request Success Rate */}
      <div className='flex min-w-0 flex-col justify-between gap-2 border-b border-dashed p-4 lg:border-r xl:border-b-0'>
        <div className='flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground'>
          <span>{t('kpi.successTitle')}</span>
          <StatusBadge tone='neutral'>
            {t('kpi.sloBadge', { value: slo.toFixed(1) })}
          </StatusBadge>
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span
            data-testid='kpi-success-value'
            className={cn(
              'text-2xl font-semibold tracking-tight tabular-nums',
              success == null
                ? 'text-foreground'
                : success < slo
                  ? 'text-warning'
                  : 'text-success',
            )}
          >
            {formatPercentValue(success)}
          </span>
          <span
            className={cn(
              'text-xs font-medium',
              success == null
                ? 'text-muted-foreground'
                : success < slo
                  ? 'text-warning'
                  : 'text-success',
            )}
          >
            {success == null
              ? '—'
              : success < slo
                ? t('kpi.sloBelow')
                : t('kpi.sloMet')}
          </span>
        </div>
        <MiniSparkline
          values={trends.map((pt) => pt.success_rate_percent)}
          strokeClass='stroke-success'
          fillClass='fill-success/10'
        />
        <div className='flex items-center justify-between gap-2 text-xs text-muted-foreground tabular-nums'>
          <span className='truncate'>
            {t('kpi.successSub', {
              count: formatNumber(summary.status_5xx_count),
            })}
          </span>
          <span className='shrink-0'>
            {t('kpi.errorRateSub', {
              value: success == null ? '—' : (100 - success).toFixed(2),
            })}
          </span>
        </div>
      </div>

      {/* Current Total RPS */}
      <div className='flex min-w-0 flex-col justify-between gap-2 border-b border-dashed p-4 sm:border-r lg:border-r-0 xl:border-r xl:border-b-0'>
        <div className='flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground'>
          <span>{t('kpi.rpsTitle')}</span>
          <span className='font-mono'>req/s</span>
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span
            data-testid='kpi-rps-value'
            className='font-mono text-2xl font-semibold tracking-tight tabular-nums'
          >
            {formatCompact(summary.current_rps)}
          </span>
          <span className='text-xs text-muted-foreground'>
            {t('kpi.rpsWindowHint')}
          </span>
        </div>
        <MiniSparkline
          values={trends.map((pt) => pt.rps)}
          strokeClass='stroke-primary'
          fillClass='fill-primary/10'
        />
        <div className='flex items-center justify-between gap-2 text-xs text-muted-foreground tabular-nums'>
          <span className='truncate'>
            {t('kpi.rpsSub', { peak: formatCompact(summary.peak_rps) })}
          </span>
          <span className='shrink-0 font-mono'>
            {formatCompact(summary.total_requests)}
          </span>
        </div>
      </div>

      {/* Edge / Origin RTT */}
      <div className='flex min-w-0 flex-col justify-between gap-2 border-b border-dashed p-4 sm:border-b-0 sm:border-r lg:border-b-0'>
        <div className='flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground'>
          <span>{t('kpi.latencyTitle')}</span>
          <span className='font-mono'>ms</span>
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span
            data-testid='kpi-latency-value'
            className={cn(
              'font-mono text-2xl font-semibold tracking-tight tabular-nums',
              isLatencyHigh && 'text-warning',
            )}
          >
            {avgEdgeRtt == null ? (
              '—'
            ) : (
              <>
                {avgEdgeRtt.toFixed(1)}
                <span className='ml-1 text-sm font-medium text-muted-foreground'>
                  ms
                </span>
              </>
            )}
          </span>
          <span
            className={cn(
              'text-xs font-medium',
              !hasLatencySample
                ? 'text-muted-foreground'
                : isLatencyHigh
                  ? 'text-warning'
                  : 'text-muted-foreground',
            )}
          >
            {!hasLatencySample
              ? t('kpi.latencyNoSample')
              : isLatencyHigh
                ? t('kpi.latencyHigh')
                : t('kpi.latencySteady')}
          </span>
        </div>
        <MiniSparkline
          values={trends.map((pt) => pt.avg_tcp_rtt_ms)}
          strokeClass='stroke-chart-2'
          fillClass='fill-chart-2/10'
        />
        <div className='flex items-center justify-between gap-2 font-mono text-xs text-muted-foreground tabular-nums'>
          <span className='truncate'>
            {t('kpi.originRttLabel', {
              value:
                avgOriginRtt == null ? '—' : `${avgOriginRtt.toFixed(1)}ms`,
            })}
          </span>
          <span className='shrink-0'>
            {t('kpi.p95Label', {
              value:
                summary.p95_tcp_rtt_ms == null
                  ? '—'
                  : `${summary.p95_tcp_rtt_ms.toFixed(1)}ms`,
            })}
          </span>
        </div>
      </div>

      {/* Resource Anomaly Shortcut */}
      <button
        type='button'
        data-testid='kpi-resource-shortcut'
        onClick={onSelectResourceAlerts}
        className='flex min-w-0 flex-col justify-between gap-2 p-4 text-left transition-colors hover:bg-muted/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:col-span-2 lg:col-span-2 xl:col-span-1'
      >
        <div className='flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground'>
          <span>{t('kpi.resourceTitle')}</span>
          <span className='text-primary'>{t('kpi.resourceFilterHint')}</span>
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span
            data-testid='kpi-resource-value'
            className={cn(
              'text-2xl font-semibold tracking-tight tabular-nums',
              summary.resource_anomaly_nodes > 0
                ? 'text-warning'
                : 'text-success',
            )}
          >
            {summary.resource_anomaly_nodes}
            {t('kpi.resourceUnit') ? (
              <span className='ml-1 text-sm font-medium text-muted-foreground'>
                {t('kpi.resourceUnit')}
              </span>
            ) : null}
          </span>
          <span
            className={cn(
              'text-xs font-medium',
              summary.resource_anomaly_nodes > 0
                ? 'text-warning'
                : 'text-success',
            )}
          >
            {summary.resource_anomaly_nodes > 0
              ? t('kpi.resourceWarn')
              : t('kpi.resourceOk')}
          </span>
        </div>
        <div className='flex flex-wrap gap-1.5'>
          <StatusBadge
            tone={summary.high_cpu_nodes > 0 ? 'warning' : 'neutral'}
          >
            {t('kpi.cpuCount', { count: summary.high_cpu_nodes })}
          </StatusBadge>
          <StatusBadge
            tone={summary.high_memory_nodes > 0 ? 'destructive' : 'neutral'}
          >
            {t('kpi.memCount', { count: summary.high_memory_nodes })}
          </StatusBadge>
          <StatusBadge
            tone={summary.high_storage_nodes > 0 ? 'warning' : 'neutral'}
          >
            {t('kpi.diskCount', { count: summary.high_storage_nodes })}
          </StatusBadge>
        </div>
        <div className='text-xs text-muted-foreground tabular-nums'>
          {t('kpi.resourceThreshold', {
            warn: thresholds.cpu_warning_pct,
            crit: thresholds.cpu_critical_pct,
          })}
        </div>
      </button>
    </section>
  );
}
