'use client';

import Link from 'next/link';
import {
  Activity,
  ArrowDown,
  ArrowUp,
  ExternalLink,
  Radar,
  Server,
} from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyState,
  ListActionButton,
  ListActions,
  SearchInput,
  SectionCard,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type {
  NodeFleetRange,
  NodeFleetRow,
  NodeFleetThresholds,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  formatBytesPerSecond,
  formatRelativeTime,
  isWSConnectedLastSeen,
} from '../../components/node-utils';
import { FleetUptimeStrip } from './fleet-uptime-strip';
import {
  buildNodeAccessLogsHref,
  buildSparklinePolyline,
  type FleetFilterKey,
  type FleetSortKey,
  formatCompact,
  formatLatencyMs,
  formatNumber,
  formatPercentValue,
  getFleetHealthTone,
  isAnomalyNode,
  isResourceAlertNode,
  requestHealthColors,
} from './fleet-utils';

function InlineRpsSpark({
  values,
  critical,
}: {
  values: number[];
  critical: boolean;
}) {
  const geom = buildSparklinePolyline(values, 56, 18);
  if (!geom) return null;
  return (
    <svg
      width='56'
      height='18'
      viewBox='0 0 56 18'
      preserveAspectRatio='none'
      className='shrink-0'
      aria-hidden='true'
    >
      <polyline
        points={geom.line}
        fill='none'
        strokeWidth='1.4'
        strokeLinejoin='round'
        className={critical ? 'stroke-destructive' : 'stroke-primary'}
      />
    </svg>
  );
}

function ResourceBarRow({
  label,
  value,
  warnAt,
  critAt,
  defaultBarClass,
}: {
  label: string;
  value: number | null;
  warnAt: number;
  critAt: number;
  defaultBarClass: string;
}) {
  const clamped = value == null ? 0 : Math.min(100, Math.max(0, value));
  const isCrit = value != null && value >= critAt;
  const isWarn = value != null && !isCrit && value >= warnAt;

  return (
    <div className='grid grid-cols-[2.25rem_1fr_2.75rem] items-center gap-1.5 text-xs'>
      <span className='text-muted-foreground'>{label}</span>
      <div className='h-1.5 overflow-hidden rounded-full bg-muted'>
        {value != null ? (
          <div
            className={cn(
              'h-full rounded-full transition-all',
              isCrit
                ? 'bg-destructive'
                : isWarn
                  ? 'bg-warning'
                  : defaultBarClass,
            )}
            style={{ width: `${clamped}%` }}
          />
        ) : null}
      </div>
      <span
        className={cn(
          'text-right font-mono tabular-nums',
          value == null
            ? 'text-muted-foreground'
            : isCrit
              ? 'font-semibold text-destructive'
              : isWarn
                ? 'font-semibold text-warning'
                : 'text-foreground/85',
        )}
      >
        {value == null ? '—' : `${value.toFixed(1)}%`}
      </span>
    </div>
  );
}

export function FleetNodesTable({
  periods,
  allNodes,
  rows,
  thresholds,
  range,
  generatedAt,
  filter,
  search,
  sortKey,
  sortDir,
  selectedNodeId,
  onFilterChange,
  onSearchChange,
  onSortChange,
  onClearFilters,
  onInspectNode,
}: {
  periods: string[];
  allNodes: NodeFleetRow[];
  rows: NodeFleetRow[];
  thresholds: NodeFleetThresholds;
  range: NodeFleetRange;
  generatedAt?: string;
  filter: FleetFilterKey;
  search: string;
  sortKey: FleetSortKey;
  sortDir: 'asc' | 'desc';
  selectedNodeId: number | null;
  onFilterChange: (next: FleetFilterKey) => void;
  onSearchChange: (next: string) => void;
  onSortChange: (key: FleetSortKey) => void;
  onClearFilters: () => void;
  onInspectNode: (node: NodeFleetRow) => void;
}) {
  const t = useTranslations('nodeObservability.table');
  const tn = useTranslations('nodes');

  const counts = {
    all: allNodes.length,
    anomaly: allNodes.filter(isAnomalyNode).length,
    resource: allNodes.filter((n) =>
      isResourceAlertNode(n, thresholds.cpu_warning_pct),
    ).length,
    offline: allNodes.filter(
      (n) => n.status === 'offline' || n.status === 'quarantined',
    ).length,
  };

  const renderSortButton = (key: FleetSortKey, label: string) => {
    const active = sortKey === key;
    const Icon = sortDir === 'asc' ? ArrowUp : ArrowDown;
    return (
      <button
        type='button'
        data-testid={`sort-${key}`}
        onClick={() => onSortChange(key)}
        className={cn(
          'inline-flex items-center gap-1 whitespace-nowrap transition-colors hover:text-foreground',
          active && 'font-semibold text-foreground',
        )}
      >
        <span>{label}</span>
        {active ? (
          <Icon className='size-3 shrink-0' aria-hidden='true' />
        ) : null}
      </button>
    );
  };

  const uptimeStatusLabel = (node: NodeFleetRow) => {
    if (node.status === 'offline') return t('uptimeOffline');
    if (node.status === 'quarantined') return t('uptimeMaintenance');
    if (node.status === 'pending' || node.uptime_percent == null)
      return t('uptimePending');
    return t('segmentOnline');
  };

  return (
    <SectionCard
      icon={Server}
      title={t('title')}
      description={t('description')}
      contentClassName='p-0'
    >
      <div className='flex flex-wrap items-center justify-between gap-2.5 px-4 pb-3'>
        <div
          className='flex flex-wrap items-center gap-1.5'
          role='group'
          aria-label={t('title')}
        >
          {(
            [
              { key: 'all', label: t('filters.all') },
              { key: 'anomaly', label: t('filters.anomaly') },
              { key: 'resource', label: t('filters.resource') },
              { key: 'offline', label: t('filters.offline') },
            ] as const
          ).map((item) => {
            const active = filter === item.key;
            return (
              <button
                key={item.key}
                type='button'
                data-testid={`fleet-filter-${item.key}`}
                aria-pressed={active}
                onClick={() => onFilterChange(item.key)}
                className={cn(
                  'inline-flex h-7 items-center gap-1.5 rounded-full border border-dashed px-2.5 text-xs font-medium transition-colors',
                  active
                    ? 'border-primary bg-primary/10 text-foreground'
                    : 'bg-transparent text-muted-foreground hover:bg-muted/60 hover:text-foreground',
                )}
              >
                <span>{item.label}</span>
                <span
                  className={cn(
                    'tabular-nums',
                    active ? 'text-primary' : 'text-muted-foreground',
                  )}
                >
                  {counts[item.key]}
                </span>
              </button>
            );
          })}
        </div>

        <SearchInput
          data-testid='fleet-search-input'
          value={search}
          onValueChange={onSearchChange}
          placeholder={t('searchPlaceholder')}
          containerClassName='w-full sm:w-64'
        />
      </div>

      {allNodes.length === 0 ? (
        <div className='border-t border-dashed px-4 py-6'>
          <EmptyState
            bordered={false}
            compact
            icon={Server}
            title={t('emptyTitle')}
            description={t('emptyDesc')}
            action={
              <Button variant='dashed' size='sm' asChild>
                <Link href='/nodes'>{t('goToNodes')}</Link>
              </Button>
            }
          />
        </div>
      ) : rows.length === 0 ? (
        <div
          data-testid='fleet-filter-empty'
          className='border-t border-dashed px-4 py-6'
        >
          <EmptyState
            bordered={false}
            compact
            icon={Server}
            title={t('filterEmptyTitle')}
            description={t('filterEmptyDesc')}
            actionText={t('clearFilters')}
            onAction={onClearFilters}
          />
        </div>
      ) : (
        <DataTableFrame className='rounded-none border-x-0 border-b-0 border-t'>
          <Table data-testid='fleet-nodes-table'>
            <TableHeader>
              <TableRow className='border-dashed bg-muted/30 hover:bg-muted/30'>
                <TableHead className='h-9 pl-4 text-xs'>
                  {t('columns.node')}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('severity', t('columns.health'))}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('uptime', t('columns.uptime', { range }))}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('success', t('columns.success'))}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('rps', t('columns.rps'))}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('latency', t('columns.latency'))}
                </TableHead>
                <TableHead className='h-9 text-xs'>
                  {renderSortButton('memory', t('columns.resources'))}
                </TableHead>
                <TableHead className='h-9 pr-4 text-center text-xs'>
                  {t('columns.actions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((node) => {
                const isCritical =
                  node.health_state === 'critical' ||
                  node.health_state === 'offline';
                const isWarning = node.health_state === 'warning';
                const selected = selectedNodeId === node.id;
                const edgeTone =
                  node.edge_status === 'healthy'
                    ? 'neutral'
                    : node.edge_status === 'unhealthy'
                      ? 'destructive'
                      : 'neutral';
                const edgeLabel =
                  node.edge_status === 'healthy'
                    ? t('edgeHealthy')
                    : node.edge_status === 'unhealthy'
                      ? t('edgeUnhealthy')
                      : t('edgeUnknown');

                return (
                  <TableRow
                    key={node.node_id}
                    data-testid={`fleet-node-row-${node.id}`}
                    tabIndex={0}
                    onClick={() => onInspectNode(node)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        onInspectNode(node);
                      }
                    }}
                    className={cn(
                      'cursor-pointer border-dashed align-middle transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring',
                      selected && 'bg-primary/5',
                      isCritical && 'shadow-[inset_3px_0_0_var(--destructive)]',
                      isWarning && 'shadow-[inset_3px_0_0_var(--warning)]',
                    )}
                  >
                    <TableCell className='py-3 pl-4'>
                      <div className='flex flex-col gap-0.5'>
                        <div className='flex flex-wrap items-center gap-1.5'>
                          <span className='font-semibold text-foreground'>
                            {node.name}
                          </span>
                          {node.active_alert_count > 0 ? (
                            <StatusBadge
                              tone={
                                node.critical_alert_count > 0
                                  ? 'destructive'
                                  : 'warning'
                              }
                            >
                              {t('alertCount', {
                                count: node.active_alert_count,
                              })}
                            </StatusBadge>
                          ) : null}
                        </div>
                        <span className='text-xs text-muted-foreground'>
                          {node.geo_name || '—'}
                        </span>
                      </div>
                    </TableCell>

                    <TableCell className='py-3'>
                      <div className='flex flex-col items-start gap-1'>
                        <div className='flex flex-wrap items-center gap-1'>
                          <StatusBadge
                            dot
                            tone={getFleetHealthTone(node.health_state)}
                          >
                            {t(`healthStates.${node.health_state}`)}
                          </StatusBadge>
                          <StatusBadge tone={edgeTone}>{edgeLabel}</StatusBadge>
                        </div>
                        <span className='font-mono text-xs text-muted-foreground tabular-nums'>
                          {isWSConnectedLastSeen(node.last_seen_at)
                            ? t('wsConnected')
                            : node.last_seen_at
                              ? formatRelativeTime(node.last_seen_at, tn)
                              : '—'}
                          {node.current_version
                            ? ` · ${node.current_version}`
                            : ''}
                        </span>
                      </div>
                    </TableCell>

                    <TableCell className='min-w-[136px] py-3'>
                      <div className='flex flex-col gap-1.5'>
                        <div className='flex items-baseline justify-between gap-2 text-xs'>
                          <span
                            className={cn(
                              'font-semibold tabular-nums',
                              node.uptime_percent != null &&
                                node.uptime_percent < 99
                                ? 'text-destructive'
                                : node.uptime_percent != null &&
                                    node.uptime_percent < 99.8
                                  ? 'text-warning'
                                  : 'text-foreground',
                            )}
                          >
                            {formatPercentValue(node.uptime_percent)}
                          </span>
                          <span className='text-muted-foreground'>
                            {uptimeStatusLabel(node)}
                          </span>
                        </div>
                        <FleetUptimeStrip
                          periods={periods}
                          segments={node.uptime_segments}
                          traffic={node.uptime_traffic}
                          thresholds={thresholds}
                        />
                      </div>
                    </TableCell>

                    <TableCell className='py-3'>
                      {node.success_rate_percent == null ? (
                        <div className='flex flex-col'>
                          <span className='font-mono text-xs text-muted-foreground'>
                            —
                          </span>
                          <span className='text-xs text-muted-foreground'>
                            {t('noTraffic')}
                          </span>
                        </div>
                      ) : (
                        <div className='flex flex-col gap-0.5'>
                          <span
                            className={cn(
                              'text-sm font-semibold tabular-nums',
                              requestHealthColors(
                                node.success_rate_percent,
                                thresholds,
                              ).text,
                            )}
                          >
                            {formatPercentValue(node.success_rate_percent)}
                          </span>
                          <span className='font-mono text-xs text-muted-foreground tabular-nums'>
                            {node.status_5xx_count > 0 ? (
                              <Link
                                data-testid={`fleet-node-5xx-link-${node.id}`}
                                href={buildNodeAccessLogsHref(
                                  node.node_id,
                                  range,
                                  {
                                    generatedAt,
                                    statusClass: '5xx',
                                  },
                                )}
                                onClick={(e) => e.stopPropagation()}
                                className='text-destructive underline-offset-2 hover:underline'
                              >
                                5xx: {formatNumber(node.status_5xx_count)}
                              </Link>
                            ) : (
                              <>5xx: {formatNumber(node.status_5xx_count)}</>
                            )}{' '}
                            · 4xx: {formatCompact(node.status_4xx_count)}
                          </span>
                        </div>
                      )}
                    </TableCell>

                    <TableCell className='py-3'>
                      <div className='flex flex-col gap-0.5'>
                        <div className='flex items-center gap-2'>
                          <span className='min-w-[52px] font-mono text-xs font-semibold tabular-nums'>
                            {formatCompact(node.current_rps)}
                          </span>
                          {node.status === 'online' ? (
                            <InlineRpsSpark
                              values={node.rps_sparkline}
                              critical={isCritical}
                            />
                          ) : null}
                        </div>
                        <span className='font-mono text-xs text-muted-foreground tabular-nums'>
                          ↑{' '}
                          {node.net_out == null
                            ? '—'
                            : formatBytesPerSecond(node.net_out)}
                        </span>
                      </div>
                    </TableCell>

                    <TableCell className='py-3'>
                      {node.avg_tcp_rtt_ms == null &&
                      node.avg_origin_tcp_rtt_ms == null ? (
                        <div className='flex flex-col'>
                          <span className='font-mono text-xs text-muted-foreground'>
                            —
                          </span>
                          <span className='text-xs text-muted-foreground'>
                            {t('noSample')}
                          </span>
                        </div>
                      ) : (
                        <div className='flex flex-col gap-0.5 font-mono text-xs tabular-nums'>
                          <div className='flex items-baseline gap-1.5 whitespace-nowrap'>
                            <span className='font-sans text-muted-foreground'>
                              {t('edgeRttShort')}
                            </span>
                            <span
                              className={cn(
                                'font-semibold',
                                node.avg_tcp_rtt_ms != null &&
                                  node.avg_tcp_rtt_ms >
                                    thresholds.latency_warning_ms &&
                                  'text-warning',
                              )}
                            >
                              {formatLatencyMs(node.avg_tcp_rtt_ms)}
                            </span>
                            {node.p95_tcp_rtt_ms != null ? (
                              <span className='text-muted-foreground'>
                                P95 {Math.round(node.p95_tcp_rtt_ms)}ms
                              </span>
                            ) : null}
                          </div>
                          <div className='flex items-baseline gap-1.5 whitespace-nowrap text-muted-foreground'>
                            <span className='font-sans'>
                              {t('originRttShort')}
                            </span>
                            <span
                              className={cn(
                                node.avg_origin_tcp_rtt_ms != null &&
                                  node.avg_origin_tcp_rtt_ms >
                                    thresholds.latency_warning_ms &&
                                  'font-semibold text-warning',
                              )}
                            >
                              {formatLatencyMs(node.avg_origin_tcp_rtt_ms)}
                            </span>
                            {node.p95_origin_tcp_rtt_ms != null ? (
                              <span>
                                P95 {Math.round(node.p95_origin_tcp_rtt_ms)}ms
                              </span>
                            ) : null}
                          </div>
                        </div>
                      )}
                    </TableCell>

                    <TableCell className='min-w-[176px] py-3'>
                      <div className='flex flex-col gap-1'>
                        <ResourceBarRow
                          label={t('resourceLabels.cpu')}
                          value={node.cpu_usage_percent}
                          warnAt={thresholds.cpu_warning_pct}
                          critAt={thresholds.cpu_critical_pct}
                          defaultBarClass='bg-chart-1'
                        />
                        <ResourceBarRow
                          label={t('resourceLabels.mem')}
                          value={node.memory_usage_percent}
                          warnAt={thresholds.memory_warning_pct}
                          critAt={thresholds.memory_critical_pct}
                          defaultBarClass='bg-chart-2'
                        />
                        <ResourceBarRow
                          label={t('resourceLabels.disk')}
                          value={node.storage_usage_percent}
                          warnAt={thresholds.storage_warning_pct}
                          critAt={thresholds.storage_critical_pct}
                          defaultBarClass='bg-chart-4'
                        />
                      </div>
                    </TableCell>

                    <TableCell className='py-3 pr-4 text-center'>
                      <ListActions stopPropagation>
                        <ListActionButton
                          data-testid={`fleet-action-inspect-${node.id}`}
                          icon={Activity}
                          label={t('actions.inspect')}
                          onClick={() => onInspectNode(node)}
                        />
                        <ListActionButton
                          data-testid={`fleet-action-ping-${node.id}`}
                          icon={Radar}
                          label={t('actions.ping')}
                          href='/nodes/ping'
                        />
                        <ListActionButton
                          data-testid={`fleet-action-detail-${node.id}`}
                          icon={ExternalLink}
                          label={t('actions.detail')}
                          href={`/nodes/detail?id=${node.id}`}
                        />
                      </ListActions>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </DataTableFrame>
      )}

      <div className='flex flex-wrap items-center justify-between gap-2 border-t border-dashed px-4 py-2.5 text-xs text-muted-foreground'>
        <span className='tabular-nums'>
          {t('footerCount', { shown: rows.length, total: allNodes.length })}
        </span>
        <span className='font-mono'>{t('footerSource')}</span>
      </div>
    </SectionCard>
  );
}
