'use client';

import Link from 'next/link';
import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Cpu,
  FileText,
  Fingerprint,
  Package,
  Trash2,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  ErrorInline,
  LoadingStateWithBorder,
  Sensitive,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import { getFormattingLocale } from '@/i18n/format';
import type { NodeHealthEvent, NodeItem } from '@/lib/services/openflare';
import { NodeService } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

import { TrafficTrendChart } from '../../components/dashboard/traffic-trend-chart';
import { DistributionList } from './distribution-list';
import { NetworkTrendChart } from './network-trend-chart';
import {
  NodeErrorBanner,
  NodeInfoRow,
  NodeKpiCard,
  NodeSectionCard,
} from './node-detail-primitives';
import {
  nodeObservabilityKey,
  useNodeObservabilityQuery,
} from './node-observability-query';
import { NodeStatusBadge } from './node-status-badge';
import {
  formatMetricCount,
  formatPercent,
  formatRelativeTime,
  formatUsageRatio,
  getApplyLabel,
  getApplyTone,
  getEdgeStatusLabel,
  getEdgeStatusTone,
  getErrorMessage,
  getHealthEventLabel,
  getHealthEventMessage,
  getHealthEventTone,
  getNodeStatusLabel,
  getNodeStatusTone,
  isMeaningfulTime,
  nodeAddresses,
} from './node-utils';

type HealthEventFilter = 'all' | 'active' | 'resolved';

function HealthEventTimeline({
  events,
  allEventsCount,
  healthEventFilter,
  onFilterChange,
  onCleanup,
  cleanupPending,
}: {
  events: NodeHealthEvent[];
  allEventsCount: number;
  healthEventFilter: HealthEventFilter;
  onFilterChange: (filter: HealthEventFilter) => void;
  onCleanup: () => void;
  cleanupPending: boolean;
}) {
  const t = useTranslations('nodes');
  return (
    <Card id='health-events' className='scroll-mt-4 border-dashed shadow-none'>
      <CardHeader className='flex-row items-center justify-between space-y-0'>
        <div>
          <CardTitle className='text-base font-semibold'>
            {t('obs.eventsTitle')}
          </CardTitle>
          <CardDescription>{t('obs.eventsDesc')}</CardDescription>
        </div>
        <Button
          variant='outline'
          size='sm'
          className='h-7 text-xs text-destructive hover:text-destructive'
          disabled={cleanupPending || allEventsCount === 0}
          onClick={onCleanup}
        >
          <Trash2 className='size-3.5 mr-1' />
          {t('obs.cleanupLogs')}
        </Button>
      </CardHeader>
      <CardContent className='space-y-4'>
        {allEventsCount > 0 ? (
          <>
            <div className='flex flex-wrap gap-2'>
              {(
                [
                  ['all', t('obs.filterAll')],
                  ['active', t('obs.filterActive')],
                  ['resolved', t('obs.filterResolved')],
                ] as const
              ).map(([filter, label]) => (
                <Button
                  key={filter}
                  type='button'
                  variant={
                    healthEventFilter === filter ? 'secondary' : 'outline'
                  }
                  size='sm'
                  className='h-7 text-xs rounded-full'
                  onClick={() => onFilterChange(filter)}
                >
                  {label}
                </Button>
              ))}
            </div>

            {events.length === 0 ? (
              <p className='text-sm text-muted-foreground'>
                {t('obs.filterEmpty')}
              </p>
            ) : null}

            {events.slice(0, 8).map((event) => (
              <div
                key={`${event.event_type}-${event.last_triggered_at}-${event.status}`}
                className='rounded-lg border border-dashed px-4 py-3'
              >
                <div className='flex flex-wrap items-center gap-2'>
                  <NodeStatusBadge
                    label={getHealthEventLabel(event, t)}
                    tone={getHealthEventTone(event)}
                  />
                  <NodeStatusBadge
                    label={
                      event.status === 'active'
                        ? t('obs.filterActive')
                        : t('obs.filterResolved')
                    }
                    tone={event.status === 'active' ? 'warning' : 'success'}
                  />
                </div>
                <p className='mt-2 text-sm wrap-anywhere text-muted-foreground'>
                  {getHealthEventMessage(event, t)}
                </p>
                <div className='mt-2 grid gap-1 text-xs text-muted-foreground md:grid-cols-3'>
                  <p>
                    {t('obs.firstTriggered')}
                    {isMeaningfulTime(event.first_triggered_at)
                      ? ` ${formatDateTime(event.first_triggered_at)}`
                      : ' —'}
                  </p>
                  <p>
                    {t('obs.lastTriggered')}
                    {isMeaningfulTime(event.last_triggered_at)
                      ? ` ${formatDateTime(event.last_triggered_at)}`
                      : ' —'}
                  </p>
                  <p>
                    {t('obs.resolvedAt')}
                    {isMeaningfulTime(event.resolved_at) && event.resolved_at
                      ? ` ${formatDateTime(event.resolved_at)}`
                      : ' —'}
                  </p>
                </div>
              </div>
            ))}
          </>
        ) : (
          <p className='text-sm text-muted-foreground'>{t('obs.noEvents')}</p>
        )}
      </CardContent>
    </Card>
  );
}

function EdgeProxyObservability({ nodeId }: { nodeId: number }) {
  const t = useTranslations('nodes');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();
  const [healthEventFilter, setHealthEventFilter] =
    useState<HealthEventFilter>('all');
  const [cleanupOpen, setCleanupOpen] = useState(false);
  const observabilityQuery = useNodeObservabilityQuery(nodeId);

  const cleanupMutation = useMutation({
    mutationFn: () => NodeService.cleanupHealthEvents(nodeId),
    onSuccess: async (result) => {
      toast.success(
        result.deleted_count > 0
          ? t('obs.cleaned', { count: result.deleted_count })
          : t('obs.nothingToClean'),
      );
      setCleanupOpen(false);
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: nodeObservabilityKey(nodeId),
        }),
        queryClient.invalidateQueries({
          queryKey: ['openflare', 'dashboard', 'overview'],
        }),
      ]);
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  if (observabilityQuery.isPending) {
    return <LoadingStateWithBorder description={t('obs.loading')} />;
  }
  if (observabilityQuery.isError) {
    return (
      <ErrorInline
        message={getErrorMessage(observabilityQuery.error, t('requestFailed'))}
        onRetry={() => void observabilityQuery.refetch()}
      />
    );
  }

  const {
    analytics,
    health_events: healthEvents,
    metric_snapshots,
    trends,
  } = observabilityQuery.data;
  const latestMetric = metric_snapshots.at(-1);
  const activeHealthEvents = healthEvents.filter(
    (event) => event.status === 'active',
  );
  const resolvedHealthEvents = healthEvents.filter(
    (event) => event.status === 'resolved',
  );
  const filteredHealthEvents =
    healthEventFilter === 'all'
      ? healthEvents
      : healthEventFilter === 'active'
        ? activeHealthEvents
        : resolvedHealthEvents;
  const latestHealthEvent = activeHealthEvents[0];
  const trafficSummary = analytics?.traffic;
  const healthSummary = analytics?.health;
  const distributions = analytics?.distributions;
  const statusCodeDistribution = (distributions?.status_codes ?? []).map(
    ({ key, value }) => ({ label: key, value }),
  );
  const topDomains = (distributions?.top_domains ?? []).map(
    ({ key, value }) => ({ label: key, value }),
  );
  const dominantStatusCode = statusCodeDistribution[0];
  const dominantDomain = topDomains[0];
  const topSourceCountry = distributions?.source_countries?.[0];
  const storageUsageRatio = formatUsageRatio(
    latestMetric?.storage_used_bytes,
    latestMetric?.storage_total_bytes,
  );

  const cleanupConfirmDialog = (
    <ConfirmDialog
      open={cleanupOpen}
      onOpenChange={setCleanupOpen}
      title={t('obs.cleanupTitle')}
      description={t('obs.cleanupDesc')}
      confirmLabel={
        cleanupMutation.isPending ? t('obs.cleaning') : t('obs.confirmCleanup')
      }
      cancelLabel={tc('cancel')}
      loading={cleanupMutation.isPending}
      onConfirm={() => cleanupMutation.mutate()}
    />
  );

  return (
    <div className='flex flex-col gap-6'>
      <div className='grid gap-4 md:grid-cols-2 xl:grid-cols-4'>
        <NodeKpiCard
          label={t('obs.diag')}
          value={
            activeHealthEvents.length
              ? t('obs.activeIssues', { count: activeHealthEvents.length })
              : t('obs.stable')
          }
          hint={
            latestHealthEvent
              ? getHealthEventLabel(latestHealthEvent, t)
              : t('obs.noActiveEvents')
          }
        />
        <NodeKpiCard
          label={t('obs.windowRequests')}
          value={formatMetricCount(trafficSummary?.request_count)}
          hint={
            trafficSummary
              ? t('obs.windowVisitorsHint', {
                  visitors: formatMetricCount(
                    trafficSummary.unique_visitor_count,
                  ),
                  rate: trafficSummary.error_rate_percent.toFixed(1),
                })
              : t('obs.noWindowSummary')
          }
        />
        <NodeKpiCard
          label={t('obs.capacityPressure')}
          value={
            healthSummary?.has_capacity_risk
              ? t('obs.needsAttention')
              : t('obs.normalRange')
          }
          hint={
            latestMetric
              ? t('obs.cpuStorage', {
                  cpu: formatPercent(latestMetric.cpu_usage_percent),
                  storage: formatPercent(storageUsageRatio),
                })
              : t('obs.noResourceSnapshot')
          }
        />
        <NodeKpiCard
          label={t('obs.sourceSignal')}
          value={topSourceCountry?.key ?? '—'}
          hint={
            topSourceCountry
              ? t('obs.requestTimes', {
                  count: topSourceCountry.value.toLocaleString(
                    getFormattingLocale(),
                  ),
                })
              : t('obs.noSourceDist')
          }
        />
      </div>
      <div className='grid gap-6 xl:grid-cols-2'>
        <TrafficTrendChart
          points={trends?.traffic_24h ?? []}
          description={t('obs.trafficTrendDesc')}
          compactSummary
        />
        <NetworkTrendChart points={trends?.network_24h ?? []} />
      </div>

      <Card className='border-dashed shadow-none'>
        <CardHeader>
          <CardTitle className='text-base font-semibold'>
            {t('obs.structureTitle')}
          </CardTitle>
          <CardDescription>{t('obs.structureDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          <div className='mb-6 grid gap-4 md:grid-cols-3'>
            <div className='rounded-lg border border-dashed px-4 py-4'>
              <p className='text-xs text-muted-foreground uppercase tracking-wide'>
                {t('obs.mainStatus')}
              </p>
              <p className='mt-3 text-2xl font-semibold'>
                {dominantStatusCode?.label ?? '—'}
              </p>
              <p className='mt-2 text-sm text-muted-foreground'>
                {dominantStatusCode
                  ? t('obs.times', { count: dominantStatusCode.value })
                  : t('obs.noStatusDist')}
              </p>
            </div>
            <div className='rounded-lg border border-dashed px-4 py-4'>
              <p className='text-xs text-muted-foreground uppercase tracking-wide'>
                {t('obs.topDomain')}
              </p>
              <p className='mt-3 truncate text-2xl font-semibold'>
                {dominantDomain?.label ?? '—'}
              </p>
              <p className='mt-2 text-sm text-muted-foreground'>
                {dominantDomain
                  ? t('obs.times', { count: dominantDomain.value })
                  : t('obs.noDomainDist')}
              </p>
            </div>
            <div className='rounded-lg border border-dashed px-4 py-4'>
              <p className='text-xs text-muted-foreground uppercase tracking-wide'>
                {t('obs.resolvedEvents')}
              </p>
              <p className='mt-3 text-2xl font-semibold'>
                {resolvedHealthEvents.length}
              </p>
              <p className='mt-2 text-sm text-muted-foreground'>
                {t('obs.resolvedHint')}
              </p>
            </div>
          </div>

          <div className='grid gap-6 xl:grid-cols-2'>
            <div>
              <p className='mb-4 text-xs text-muted-foreground uppercase tracking-wide'>
                {t('obs.statusDist')}
              </p>
              <DistributionList
                items={statusCodeDistribution}
                emptyMessage={t('obs.noStatusDist')}
              />
            </div>
            <div>
              <p className='mb-4 text-xs text-muted-foreground uppercase tracking-wide'>
                {t('obs.topDomain')}
              </p>
              <DistributionList
                items={topDomains}
                emptyMessage={t('obs.noDomainDist')}
              />
            </div>
          </div>
        </CardContent>
      </Card>

      <HealthEventTimeline
        events={filteredHealthEvents}
        allEventsCount={healthEvents.length}
        healthEventFilter={healthEventFilter}
        onFilterChange={setHealthEventFilter}
        onCleanup={() => setCleanupOpen(true)}
        cleanupPending={cleanupMutation.isPending}
      />

      {cleanupConfirmDialog}
    </div>
  );
}

export function EdgeNodeProxyTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');

  return (
    <div className='space-y-6'>
      {node.last_error ? <NodeErrorBanner message={node.last_error} /> : null}

      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        <NodeKpiCard
          label={t('kpiNodeId')}
          value={node.node_id}
          icon={Fingerprint}
        />
        <NodeKpiCard
          label={t('edge.kpiAgent')}
          value={node.version || 'unknown'}
          icon={Cpu}
        />
        <NodeKpiCard
          label={t('kpiCurrentConfig')}
          value={node.current_version || t('notApplied')}
          icon={Package}
        />
        <NodeKpiCard
          label={t('kpiLastSeen')}
          value={
            isMeaningfulTime(node.last_seen_at)
              ? formatRelativeTime(node.last_seen_at, t)
              : t('na')
          }
          icon={Activity}
        />
      </div>

      <div className='grid gap-6 xl:grid-cols-2'>
        <NodeSectionCard
          title={t('edge.runStatus')}
          description={t('edge.runStatusDesc')}
        >
          <div className='divide-y'>
            <NodeInfoRow label={t('edge.runStatus')}>
              <NodeStatusBadge
                label={getNodeStatusLabel(node.status, t)}
                tone={getNodeStatusTone(node.status)}
              />
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.edgeHealth')}>
              <NodeStatusBadge
                label={getEdgeStatusLabel(node.edge_status, t)}
                tone={getEdgeStatusTone(node.edge_status)}
              />
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.lastSeen')}>
              {isMeaningfulTime(node.last_seen_at)
                ? `${formatRelativeTime(node.last_seen_at, t)} · ${formatDateTime(node.last_seen_at)}`
                : t('na')}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.ip')}>
              {nodeAddresses(node).map(({ ip, locked }) => (
                <div key={ip} className='break-all'>
                  <Sensitive className='font-mono tabular-nums'>{ip}</Sensitive>
                  {locked ? t('lockedSuffix') : ''}
                </div>
              ))}
              {!node.ip && !node.ipv4 && !node.ipv6 && t('notConfigured')}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.geo')}>
              {node.geo_name || t('notConfigured')}
            </NodeInfoRow>
          </div>
        </NodeSectionCard>

        <NodeSectionCard
          title={t('edge.syncTitle')}
          description={t('edge.syncDesc')}
          action={
            <Button variant='outline' size='sm' className='h-8' asChild>
              <Link
                href={`/apply-logs?node_id=${encodeURIComponent(node.node_id)}`}
              >
                <FileText className='size-3.5 mr-1.5' />
                {t('applyLogs')}
              </Link>
            </Button>
          }
        >
          <div className='divide-y'>
            <NodeInfoRow label={t('edge.currentVersion')}>
              {node.current_version || t('notApplied')}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.latestApply')}>
              <NodeStatusBadge
                label={getApplyLabel(node.latest_apply_result, t)}
                tone={getApplyTone(node.latest_apply_result)}
              />
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.latestApplyAt')}>
              {isMeaningfulTime(node.latest_apply_at)
                ? `${formatRelativeTime(node.latest_apply_at, t)} · ${formatDateTime(node.latest_apply_at)}`
                : t('na')}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.agentVersion')}>
              {node.version || 'unknown'}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.edgeEngine')}>
              {node.ext_version || 'unknown'}
            </NodeInfoRow>
            <NodeInfoRow label={t('edge.autoUpdate')}>
              {node.auto_update_enabled ? t('enabled') : t('manual')}
            </NodeInfoRow>
            {node.update_requested && node.update_tag ? (
              <NodeInfoRow label={t('update.targetVersion')}>
                <NodeStatusBadge label={node.update_tag} tone='warning' />
              </NodeInfoRow>
            ) : null}
          </div>
        </NodeSectionCard>
      </div>

      <EdgeProxyObservability nodeId={node.id} />
    </div>
  );
}
