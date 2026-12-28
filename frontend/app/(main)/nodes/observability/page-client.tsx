'use client';

import { Activity, AlertTriangle, RefreshCw } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { useEffect, useMemo, useRef, useState } from 'react';

import {
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  type NodeFleetObservability,
  type NodeFleetRange,
  NodeService,
} from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import { FleetKpiStrip } from './components/fleet-kpi-strip';
import { FleetNodesTable } from './components/fleet-nodes-table';
import { FleetResourceWaterlines } from './components/fleet-resource-waterlines';
import { FleetTrendCharts } from './components/fleet-trend-charts';
import {
  filterAndSortFleetNodes,
  FLEET_RANGES,
  type FleetFilterKey,
  type FleetSortKey,
  isAnomalyNode,
} from './components/fleet-utils';
import { NodeObserveSheet } from './components/node-observe-sheet';

const ALL_GEOS_VALUE = '__all__';

export function NodeObservabilityPageClient() {
  const t = useTranslations('nodeObservability');
  const [range, setRange] = useState<NodeFleetRange>('24h');
  const [geo, setGeo] = useState<string>('');
  const [live, setLive] = useState<boolean>(true);
  const [streamVersion, setStreamVersion] = useState(0);
  const [data, setData] = useState<NodeFleetObservability | null>(null);
  const [streamStatus, setStreamStatus] = useState<
    'connecting' | 'connected' | 'reconnecting' | 'error' | 'paused'
  >('connecting');
  const [totalFleetCount, setTotalFleetCount] = useState(0);

  const [filter, setFilter] = useState<FleetFilterKey>('all');
  const [search, setSearch] = useState('');
  const [sortKey, setSortKey] = useState<FleetSortKey>('severity');
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('desc');
  const [selectedNodeId, setSelectedNodeId] = useState<number | null>(null);
  const tableRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!live) {
      setStreamStatus('paused');
      return;
    }

    let unsubscribe: (() => void) | undefined;
    const syncVisibility = () => {
      if (document.hidden) {
        unsubscribe?.();
        unsubscribe = undefined;
      } else {
        setStreamStatus((prev) =>
          prev === 'connected' ? 'connected' : 'connecting',
        );
        unsubscribe ??= NodeService.subscribeFleetObservability(range, geo, {
          onData: (payload) => {
            setData(payload);
            if (!geo) {
              setTotalFleetCount(payload.summary.total_nodes);
            }
            setStreamStatus('connected');
          },
          onError: (reconnecting) => {
            setStreamStatus(reconnecting ? 'reconnecting' : 'error');
          },
        });
      }
    };

    syncVisibility();
    document.addEventListener('visibilitychange', syncVisibility);
    return () => {
      document.removeEventListener('visibilitychange', syncVisibility);
      unsubscribe?.();
    };
  }, [geo, live, range, streamVersion]);

  const reconnect = () => {
    setStreamStatus('connecting');
    setStreamVersion((v) => v + 1);
    if (!live) setLive(true);
  };

  const allNodes = useMemo(() => data?.nodes ?? [], [data?.nodes]);
  const locale = useLocale();
  const periods = useMemo(() => {
    if (!data) return [];
    const formatter = new Intl.DateTimeFormat(locale, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: data.range === '1h' ? '2-digit' : undefined,
      hourCycle: 'h23',
    });
    return data.trends.map((point, i) =>
      formatter.formatRange(
        new Date(point.bucket_started_at),
        new Date(data.trends[i + 1]?.bucket_started_at ?? data.generated_at),
      ),
    );
  }, [data, locale]);
  const thresholds = data?.thresholds ?? {
    cpu_warning_pct: 75,
    cpu_critical_pct: 90,
    memory_warning_pct: 75,
    memory_critical_pct: 90,
    storage_warning_pct: 75,
    storage_critical_pct: 90,
    success_rate_slo_pct: 99.5,
    latency_warning_ms: 250,
  };

  const filteredRows = useMemo(
    () =>
      filterAndSortFleetNodes(allNodes, {
        filter,
        search,
        sortKey,
        sortDir,
        warnThreshold: thresholds.cpu_warning_pct,
      }),
    [allNodes, filter, search, sortDir, sortKey, thresholds.cpu_warning_pct],
  );

  const selectedNode = useMemo(
    () =>
      selectedNodeId == null
        ? null
        : (allNodes.find((n) => n.id === selectedNodeId) ?? null),
    [allNodes, selectedNodeId],
  );

  const anomalyNodes = useMemo(
    () => allNodes.filter(isAnomalyNode),
    [allNodes],
  );

  const handleSortChange = (nextKey: FleetSortKey) => {
    if (sortKey === nextKey) {
      setSortDir((prev) => (prev === 'desc' ? 'asc' : 'desc'));
      return;
    }
    setSortKey(nextKey);
    setSortDir(nextKey === 'uptime' || nextKey === 'success' ? 'asc' : 'desc');
  };

  const headerBadge = (() => {
    if (!data && streamStatus === 'error') {
      return (
        <span data-testid='header-health-badge'>
          <StatusBadge dot tone='destructive'>
            {t('badges.error')}
          </StatusBadge>
        </span>
      );
    }
    if (!data) {
      return (
        <span data-testid='header-health-badge'>
          <StatusBadge dot tone='neutral'>
            {t('badges.loading')}
          </StatusBadge>
        </span>
      );
    }
    if (data.summary.anomaly_nodes === 0) {
      return (
        <span data-testid='header-health-badge'>
          <StatusBadge dot tone='success'>
            {t('badges.healthyCount', { count: data.summary.total_nodes })}
          </StatusBadge>
        </span>
      );
    }
    return (
      <span data-testid='header-health-badge'>
        <StatusBadge
          dot
          tone={data.summary.critical_nodes > 0 ? 'destructive' : 'warning'}
        >
          {t('badges.anomalyCount', { count: data.summary.anomaly_nodes })}
        </StatusBadge>
      </span>
    );
  })();

  const streamStatusTitle = (() => {
    if (streamStatus === 'paused') return t('streamPaused');
    if (streamStatus === 'reconnecting') return t('streamReconnecting');
    if (streamStatus === 'connecting' && !data) return t('streamConnecting');
    return t('liveStream');
  })();

  return (
    <PageContainer>
      <PageHeader
        icon={Activity}
        title={t('title')}
        description={t('description')}
        badge={headerBadge}
        actions={
          <div className='flex flex-wrap items-center gap-2'>
            <Tabs
              value={range}
              onValueChange={(value) => setRange(value as NodeFleetRange)}
            >
              <TabsList className='h-8'>
                {FLEET_RANGES.map((key) => (
                  <TabsTrigger
                    key={key}
                    value={key}
                    data-testid={`fleet-range-${key}`}
                    className='h-6.5 px-2.5 text-xs'
                  >
                    {t(`ranges.${key}`)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>

            <Select
              value={geo || ALL_GEOS_VALUE}
              onValueChange={(value) =>
                setGeo(value === ALL_GEOS_VALUE ? '' : value)
              }
            >
              <SelectTrigger
                data-testid='fleet-geo-select'
                className='h-8 w-auto min-w-[120px] border-dashed text-xs'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ALL_GEOS_VALUE}>
                  {t('allGeos', {
                    count: totalFleetCount || data?.summary.total_nodes || 0,
                  })}
                </SelectItem>
                {(data?.available_geos ?? []).map((item) => (
                  <SelectItem key={item} value={item}>
                    {item}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <label
              title={streamStatusTitle}
              className='inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-dashed bg-card px-2 text-xs'
            >
              <span
                data-testid='stream-status-dot'
                aria-hidden='true'
                className={cn(
                  'size-1.5 rounded-full',
                  streamStatus === 'connected' && 'animate-pulse bg-success',
                  streamStatus === 'connecting' && 'bg-info',
                  streamStatus === 'reconnecting' && 'bg-warning',
                  streamStatus === 'error' && 'bg-destructive',
                  streamStatus === 'paused' && 'bg-muted-foreground',
                )}
              />
              <span className='whitespace-nowrap'>{t('liveStream')}</span>
              <Switch
                data-testid='fleet-live-switch'
                checked={live}
                onCheckedChange={setLive}
                className='scale-75'
              />
            </label>

            <Button
              type='button'
              variant='dashed'
              size='icon'
              data-testid='fleet-refresh-btn'
              aria-label={t('refresh')}
              onClick={reconnect}
              className='size-8'
            >
              <RefreshCw
                className={cn(
                  'size-3.5',
                  streamStatus === 'connecting' && 'animate-spin',
                )}
              />
            </Button>
          </div>
        }
      />

      {!data ? (
        streamStatus === 'error' ? (
          <div
            data-testid='fleet-error-state'
            className='rounded-xl border border-dashed bg-card p-6'
          >
            <ErrorInline
              message={t('states.errorDesc', {
                range: t(`rangeLabels.${range}`),
              })}
              onRetry={reconnect}
            />
          </div>
        ) : (
          <div data-testid='fleet-loading-state'>
            <LoadingStateWithBorder
              title={t('states.loadingTitle')}
              description={t('states.loadingDesc')}
            />
          </div>
        )
      ) : (
        <>
          {streamStatus === 'error' || streamStatus === 'reconnecting' ? (
            <ErrorInline
              message={
                streamStatus === 'reconnecting'
                  ? t('streamReconnecting')
                  : t('states.errorDesc', {
                      range: t(`rangeLabels.${range}`),
                    })
              }
              onRetry={reconnect}
            />
          ) : null}

          {anomalyNodes.length > 0 ? (
            <div
              data-testid='fleet-anomaly-banner'
              role='region'
              aria-label={t('anomalyBanner.focus')}
              className={cn(
                'flex flex-wrap items-center justify-between gap-3 rounded-xl border border-dashed px-4 py-2.5 text-xs',
                data.summary.critical_nodes > 0
                  ? 'border-destructive/30 bg-destructive/10'
                  : 'border-warning/30 bg-warning/10',
              )}
            >
              <div className='flex min-w-0 flex-1 items-center gap-2'>
                <AlertTriangle
                  aria-hidden='true'
                  className={cn(
                    'size-4 shrink-0',
                    data.summary.critical_nodes > 0
                      ? 'text-destructive'
                      : 'text-warning',
                  )}
                />
                <span className='text-foreground'>
                  {t('anomalyBanner.summary', {
                    count: anomalyNodes.length,
                    detail: anomalyNodes
                      .slice(0, 4)
                      .map(
                        (n) =>
                          `${n.name}${
                            n.issue_tags.length > 0
                              ? ` (${n.issue_tags.map((tag) => t(`issues.${tag}`)).join(' / ')})`
                              : ''
                          }`,
                      )
                      .join(' · '),
                  })}
                </span>
              </div>
              <Button
                type='button'
                variant='dashed'
                size='xs'
                data-testid='fleet-focus-anomaly-btn'
                onClick={() => {
                  setFilter((prev) => (prev === 'anomaly' ? 'all' : 'anomaly'));
                  tableRef.current?.scrollIntoView({
                    behavior: 'smooth',
                    block: 'start',
                  });
                }}
              >
                {filter === 'anomaly'
                  ? t('anomalyBanner.showAll')
                  : t('anomalyBanner.focus')}
              </Button>
            </div>
          ) : null}

          <FleetKpiStrip
            periods={periods}
            summary={data.summary}
            trends={data.trends}
            thresholds={thresholds}
            range={range}
            onSelectResourceAlerts={() => {
              setFilter('resource');
              tableRef.current?.scrollIntoView({
                behavior: 'smooth',
                block: 'start',
              });
            }}
          />

          <FleetTrendCharts
            trends={data.trends}
            thresholds={thresholds}
            range={range}
          />

          <FleetResourceWaterlines
            summary={data.summary}
            trends={data.trends}
            thresholds={thresholds}
            range={range}
          />

          <div ref={tableRef}>
            <FleetNodesTable
              periods={periods}
              allNodes={allNodes}
              rows={filteredRows}
              thresholds={thresholds}
              range={range}
              generatedAt={data.generated_at}
              filter={filter}
              search={search}
              sortKey={sortKey}
              sortDir={sortDir}
              selectedNodeId={selectedNodeId}
              onFilterChange={setFilter}
              onSearchChange={setSearch}
              onSortChange={handleSortChange}
              onClearFilters={() => {
                setFilter('all');
                setGeo('');
                setSearch('');
              }}
              onInspectNode={(node) => setSelectedNodeId(node.id)}
            />
          </div>
        </>
      )}

      <NodeObserveSheet
        node={selectedNode}
        range={range}
        generatedAt={data?.generated_at}
        live={live}
        onClose={() => setSelectedNodeId(null)}
      />
    </PageContainer>
  );
}
