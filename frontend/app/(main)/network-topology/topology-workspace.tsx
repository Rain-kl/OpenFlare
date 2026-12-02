'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'next/navigation';
import { Network, Workflow } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
} from '@/components/common';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  NetworkToolsService,
  type NetworkTopologySnapshot,
  type NetToolsProbeTaskState,
  type TopologyLink,
  type TopologyNode,
} from '@/lib/services/openflare';
import { cn, formatDateTime } from '@/lib/utils';

import { nodeKinds, topologyLinkNodes } from './topology-display';
import { TopologyGraph } from './topology-graph';
import { TopologyInspector } from './topology-inspector';
import { TopologyLinkTable, TopologyNodeTable } from './topology-tables';

export function TopologyWorkspace() {
  const t = useTranslations('networkTopology');
  const selectedId = useSearchParams().get('node') ?? undefined;
  const [selectedLinkId, setSelectedLinkId] = useState<string>();
  const [search, setSearch] = useState('');
  const [kind, setKind] = useState('all');
  const [view, setView] = useState('graph');
  const [showHeartbeats, setShowHeartbeats] = useState(false);
  const inspector = useRef<HTMLElement>(null);
  const tabs = useRef<HTMLDivElement>(null);
  const inspectionTrigger = useRef<HTMLElement | SVGElement>(null);
  const [measured, setMeasured] = useState<TopologyLink[]>([]);
  const [snapshot, setSnapshot] = useState<NetworkTopologySnapshot>();
  const [disconnected, setDisconnected] = useState(false);
  const [streamVersion, setStreamVersion] = useState(0);
  useEffect(() => {
    const stream = NetworkToolsService.openTopology();
    stream.addEventListener('topology', (event: MessageEvent<string>) => {
      try {
        setSnapshot(JSON.parse(event.data) as NetworkTopologySnapshot);
        setDisconnected(false);
      } catch {
        setDisconnected(true);
      }
    });
    stream.onerror = () => setDisconnected(true);
    return () => stream.close();
  }, [streamVersion]);
  const inventory = useMemo(() => snapshot?.nodes ?? [], [snapshot]);
  const links = useMemo(() => {
    const capturedAt = snapshot ? Date.parse(snapshot.captured_at) : 0;
    return [
      ...(snapshot?.links ?? []),
      ...measured.map(
        (link): TopologyLink =>
          link.observed_at && capturedAt - Date.parse(link.observed_at) > 60_000
            ? { ...link, status: 'stale', rtt_ms: undefined }
            : link,
      ),
    ];
  }, [snapshot, measured]);
  const selected = inventory.find((node) => node.id === selectedId);
  const selectedLink = links.find((link) => link.id === selectedLinkId);
  const inspectionId = selectedLink?.id ?? selected?.id;
  useEffect(() => {
    if (inspectionId && window.innerWidth < 1024) {
      inspector.current?.focus();
    }
  }, [inspectionId]);

  const names = useMemo(
    () => new Map(inventory.map((node) => [node.id, node.name])),
    [inventory],
  );
  const filter = search.trim().toLocaleLowerCase();
  const scope = useMemo(() => {
    const matches = inventory.filter(
      (node) =>
        (kind === 'all' || node.kind === kind) &&
        [node.name, node.group, node.region, node.address, node.node_id].some(
          (value) => value?.toLocaleLowerCase().includes(filter),
        ),
    );
    const matchedIds = new Set(matches.map((node) => node.id));
    const graphIds = new Set(matchedIds);
    const scopedLinks = links.filter((link) => {
      if (!showHeartbeats && link.protocol === 'heartbeat') return false;
      const related = topologyLinkNodes(link);
      if (!related.some((id) => matchedIds.has(id))) return false;
      for (const id of related) {
        if (names.has(id)) graphIds.add(id);
      }
      return true;
    });
    return { matches, graphIds, links: scopedLinks };
  }, [inventory, links, names, filter, kind, showHeartbeats]);

  const setNodeInUrl = (id?: string) => {
    const url = new URL(window.location.href);
    if ((url.searchParams.get('node') ?? undefined) === id) return;
    if (id) url.searchParams.set('node', id);
    else url.searchParams.delete('node');
    window.history.replaceState(null, '', url);
  };
  const rememberInspectionTrigger = () => {
    const active = document.activeElement;
    if (
      (active instanceof HTMLElement || active instanceof SVGElement) &&
      active !== document.body &&
      !inspector.current?.contains(active)
    ) {
      inspectionTrigger.current = active;
    }
  };
  const selectNode = (id: string) => {
    rememberInspectionTrigger();
    setSelectedLinkId(undefined);
    setNodeInUrl(id);
  };
  const selectLink = (id: string) => {
    rememberInspectionTrigger();
    setNodeInUrl();
    setSelectedLinkId(id);
  };
  const clearSelection = () => {
    setNodeInUrl();
    setSelectedLinkId(undefined);
  };
  const closeInspection = () => {
    clearSelection();
    const trigger = inspectionTrigger.current;
    if (trigger?.isConnected) {
      trigger.focus();
    } else {
      tabs.current
        ?.querySelector<HTMLElement>('[role=tab][aria-selected=true]')
        ?.focus();
    }
    inspectionTrigger.current = null;
  };
  const selectMeasurement = (
    source: TopologyNode,
    target: TopologyNode,
    task: NetToolsProbeTaskState,
  ) => {
    const outcome = task.nodes[0];
    if (!outcome) return;
    const observedAt = outcome.finished_at ?? task.created_at;
    const samples: TopologyLink[] = (outcome.compute ?? []).map(
      (sample, index) => ({
        id: `${task.task_id}:${sample.path_kind ?? ''}:${index}`,
        source: source.id,
        target: target.id,
        protocol: sample.path_kind ?? '',
        status: sample.outcome === 'connected' ? 'connected' : 'failed',
        rtt_ms: sample.rtt_ms,
        observed_at: observedAt,
        diagnostic_code: sample.diagnostic_code,
        detail: sample.detail,
      }),
    );
    if (outcome.ping) {
      samples.push({
        id: task.task_id,
        source: source.id,
        target: target.id,
        protocol: outcome.ping.protocol,
        status: outcome.ping.received ? 'connected' : 'failed',
        rtt_ms: outcome.ping.received ? outcome.ping.avg_ms : undefined,
        observed_at: observedAt,
      });
    }
    if (!samples.length) return;
    setKind('all');
    setSearch('');
    setView('graph');
    setMeasured(samples);
    selectLink(
      samples.find((link) => link.status === 'connected')?.id ?? samples[0].id,
    );
  };

  const resetFilters = () => {
    setSearch('');
    setKind('all');
  };
  const empty = (
    <EmptyStateWithBorder
      compact
      icon={Network}
      description={t(inventory.length ? 'noMatches' : 'empty')}
      actionText={inventory.length ? t('resetFilters') : undefined}
      onAction={resetFilters}
    />
  );

  return (
    <PageContainer className='gap-4'>
      <PageHeader
        title={t('title')}
        icon={Workflow}
        actions={
          snapshot && (
            <time
              dateTime={snapshot.captured_at}
              className='text-xs tabular-nums text-muted-foreground'
            >
              {t('snapshotTime', {
                time: formatDateTime(snapshot.captured_at),
              })}
            </time>
          )
        }
      />
      {!snapshot && !disconnected && (
        <LoadingStateWithBorder description={t('loading')} />
      )}
      {disconnected && (
        <ErrorInline
          message={t(snapshot ? 'streamDisconnected' : 'loadFailed')}
          onRetry={() => setStreamVersion((current) => current + 1)}
        />
      )}
      {snapshot && (
        <>
          <Tabs value={view} onValueChange={setView} className='min-w-0 gap-3'>
            <div className='min-w-0 border-b border-dashed'>
              <TabsList
                ref={tabs}
                variant='line'
                aria-label={t('views')}
                className='max-w-full justify-start gap-1 px-0 sm:gap-3'
              >
                <TabsTrigger value='graph'>{t('graph')}</TabsTrigger>
                <TabsTrigger value='nodes'>{t('list')}</TabsTrigger>
                <TabsTrigger value='links'>{t('links')}</TabsTrigger>
              </TabsList>
            </div>
            <div className='flex min-w-0 flex-wrap items-center justify-between gap-3'>
              <div className='flex w-full min-w-0 flex-wrap items-center gap-2 sm:w-auto'>
                <SearchInput
                  value={search}
                  onValueChange={setSearch}
                  aria-label={t('search')}
                  placeholder={t('search')}
                  className='w-full sm:w-64'
                />
                <Select value={kind} onValueChange={setKind}>
                  <SelectTrigger
                    aria-label={t('filterKind')}
                    className='w-fit min-w-28'
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value='all'>{t('allNodes')}</SelectItem>
                    {nodeKinds.map((value) => (
                      <SelectItem key={value} value={value}>
                        {t(`kind.${value}`)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              {view !== 'nodes' && (
                <div className='flex items-center gap-2'>
                  <Switch
                    id='topology-heartbeats'
                    checked={showHeartbeats}
                    onCheckedChange={setShowHeartbeats}
                  />
                  <Label htmlFor='topology-heartbeats'>
                    {t('showHeartbeats')}
                  </Label>
                </div>
              )}
            </div>
            <div
              className={cn(
                'grid min-w-0 items-start gap-3',
                inspectionId &&
                  'lg:grid-cols-[minmax(0,1fr)_minmax(17rem,20rem)]',
              )}
            >
              <div className='min-w-0'>
                <TabsContent value='graph'>
                  {scope.matches.length ? (
                    <div className='overflow-hidden rounded-lg border border-dashed bg-card'>
                      <TopologyGraph
                        inventory={inventory}
                        visibleIds={scope.graphIds}
                        links={scope.links}
                        names={names}
                        selectedId={selected?.id}
                        selectedLinkId={selectedLink?.id}
                        onClearSelection={clearSelection}
                        onSelectNode={selectNode}
                        onSelectLink={selectLink}
                      />
                      <div className='flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-dashed px-3 py-2.5 text-xs text-muted-foreground'>
                        {[
                          ['border-t-2 border-success', t('status.connected')],
                          [
                            'border-t-2 border-dashed border-destructive',
                            t('status.failed'),
                          ],
                          [
                            'border-t-2 border-dotted border-warning',
                            t('unverifiedLinks'),
                          ],
                          ...(showHeartbeats
                            ? [
                                [
                                  'border-t border-muted-foreground',
                                  t('heartbeat'),
                                ],
                              ]
                            : []),
                        ].map(([style, label]) => (
                          <span
                            key={label}
                            className='inline-flex items-center gap-1.5'
                          >
                            <span
                              className={cn('w-5', style)}
                              aria-hidden='true'
                            />
                            {label}
                          </span>
                        ))}
                        <span className='ml-auto tabular-nums'>
                          {t('nodeCount', { count: scope.graphIds.size })}
                        </span>
                      </div>
                    </div>
                  ) : (
                    empty
                  )}
                </TabsContent>
                <TabsContent value='nodes'>
                  {scope.matches.length ? (
                    <TopologyNodeTable
                      items={scope.matches}
                      selectedId={selected?.id}
                      onSelect={selectNode}
                    />
                  ) : (
                    empty
                  )}
                </TabsContent>
                <TabsContent value='links'>
                  {scope.matches.length ? (
                    <TopologyLinkTable
                      links={scope.links}
                      names={names}
                      selectedId={selectedLink?.id}
                      onSelect={selectLink}
                    />
                  ) : (
                    empty
                  )}
                </TabsContent>
              </div>
              {inspectionId && (
                <aside
                  ref={inspector}
                  aria-label={t('inspect')}
                  tabIndex={-1}
                  onKeyDown={(event) => {
                    if (event.key === 'Escape' && !event.defaultPrevented)
                      closeInspection();
                  }}
                  className='min-w-0 scroll-mt-5 rounded-lg border border-dashed bg-card focus-visible:outline-2 focus-visible:outline-ring'
                >
                  <TopologyInspector
                    node={selected}
                    link={selectedLink}
                    names={names}
                    nodes={inventory}
                    onSelectNode={selectNode}
                    onMeasured={selectMeasurement}
                    onClose={closeInspection}
                  />
                </aside>
              )}
            </div>
          </Tabs>
        </>
      )}
    </PageContainer>
  );
}
