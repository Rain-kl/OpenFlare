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
  StatusBadge,
} from '@/components/common';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Button } from '@/components/ui/button';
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
  const [linkStatus, setLinkStatus] = useState('all');
  const [showAllLatency, setShowAllLatency] = useState(false);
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
  // The tunnel name is the only operator-assigned name for a connector.
  // Topology identity and links continue to use the per-connector id.
  const inventory = useMemo(
    () =>
      (snapshot?.nodes ?? []).map((node) =>
        node.kind === 'connector'
          ? {
              ...node,
              name:
                node.group ||
                (node.name && node.name !== node.id.slice('connector:'.length)
                  ? node.name
                  : t('kind.connector')),
            }
          : node,
      ),
    [snapshot, t],
  );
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
  }, [inspectionId, view]);

  const names = useMemo(
    () => new Map(inventory.map((node) => [node.id, node.name])),
    [inventory],
  );
  const filter = search.trim().toLocaleLowerCase();
  const scope = useMemo(() => {
    const matches = inventory.filter(
      (node, index) =>
        (kind === 'all' || node.kind === kind) &&
        [
          node.name,
          snapshot?.nodes[index]?.name,
          node.group,
          node.region,
          node.address,
          node.node_id,
          ...(node.tags ?? []).map((tag) => tag.name),
        ].some((value) => value?.toLocaleLowerCase().includes(filter)),
    );
    const matchedIds = new Set(matches.map((node) => node.id));
    const graphIds = new Set(matchedIds);
    const scopedLinks = links.filter((link) => {
      if (linkStatus !== 'all' && link.status !== linkStatus) return false;
      const related = topologyLinkNodes(link);
      if (!related.some((id) => matchedIds.has(id))) return false;
      for (const id of related) {
        if (names.has(id)) graphIds.add(id);
      }
      return true;
    });
    return { matches, graphIds, links: scopedLinks };
  }, [inventory, links, names, filter, kind, linkStatus, snapshot]);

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
    setLinkStatus('all');
    setMeasured(samples);
    selectLink(
      samples.find((link) => link.status === 'connected')?.id ?? samples[0].id,
    );
  };

  const resetFilters = () => {
    setSearch('');
    setKind('all');
    setLinkStatus('all');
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

  const inspection = inspectionId && (
    <aside
      ref={inspector}
      aria-label={t('inspect')}
      tabIndex={-1}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && !event.defaultPrevented)
          closeInspection();
      }}
      className={cn(
        'min-w-0 rounded-lg border bg-card text-card-foreground focus-visible:outline-2 focus-visible:outline-ring',
        view === 'graph'
          ? 'min-h-0 overflow-y-auto overscroll-contain border-dashed'
          : 'scroll-mt-5 border-dashed',
      )}
    >
      <TopologyInspector
        node={selected}
        link={selectedLink}
        names={names}
        links={links}
        nodes={inventory}
        capturedAt={snapshot?.captured_at}
        onSelectLink={selectLink}
        onSelectNode={selectNode}
        onMeasured={selectMeasurement}
        onClose={closeInspection}
      />
    </aside>
  );
  const observed = scope.links.filter((link) => link.protocol !== 'heartbeat');
  const pending = observed.filter(
    ({ status }) => status === 'candidate' || status === 'stale',
  ).length;
  const legend = [
    ['border-t-2 border-success', t('status.connected')],
    ['border-t-2 border-dotted border-warning', t('unverifiedLinks')],
    ['border-t border-dashed border-muted-foreground', t('heartbeat')],
    ['border-t-2 border-dashed border-destructive', t('status.failed')],
  ];

  return (
    <PageContainer compact fillViewport={view === 'graph'} className='gap-2'>
      {!snapshot && (
        <>
          <PageHeader
            title={t('title')}
            icon={Workflow}
            description={t('description')}
          />
          {!disconnected && (
            <LoadingStateWithBorder description={t('loading')} />
          )}
        </>
      )}
      {disconnected && (
        <ErrorInline
          message={t(snapshot ? 'streamDisconnected' : 'loadFailed')}
          onRetry={() => setStreamVersion((current) => current + 1)}
        />
      )}
      {snapshot && (
        <Tabs
          value={view}
          onValueChange={setView}
          className='min-h-0 min-w-0 flex-1 gap-3'
        >
          <PageHeader
            title={t('title')}
            description={t('description')}
            icon={Workflow}
            actions={
              <>
                <StatusBadge dot tone={disconnected ? 'warning' : 'success'}>
                  {!disconnected && t('live')}{' '}
                  <time
                    className='tabular-nums'
                    dateTime={snapshot.captured_at}
                  >
                    {formatDateTime(snapshot.captured_at)}
                  </time>
                </StatusBadge>
                <TabsList
                  ref={tabs}
                  aria-label={t('views')}
                  className='max-w-full justify-start'
                >
                  <TabsTrigger value='graph'>{t('graph')}</TabsTrigger>
                  <TabsTrigger value='nodes'>
                    {t('nodeTabCount', { count: scope.matches.length })}
                  </TabsTrigger>
                  <TabsTrigger value='links'>
                    {t('linkTabCount', { count: scope.links.length })}
                  </TabsTrigger>
                </TabsList>
              </>
            }
          />
          <div className='flex min-w-0 shrink-0 flex-wrap items-center gap-2 rounded-lg border border-dashed px-2 py-2'>
            <SearchInput
              value={search}
              onValueChange={setSearch}
              aria-label={t('search')}
              placeholder={t('search')}
              containerClassName='min-w-0'
            />
            <Select value={kind} onValueChange={setKind}>
              <SelectTrigger
                aria-label={t('filterKind')}
                className='w-fit min-w-0 max-w-full'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('allNodes')}</SelectItem>
                {nodeKinds.map((kind) => (
                  <SelectItem key={kind} value={kind}>
                    {t(`kind.${kind}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={linkStatus} onValueChange={setLinkStatus}>
              <SelectTrigger
                aria-label={t('filterStatus')}
                className='w-fit min-w-0 max-w-full'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('allLinks')}</SelectItem>
                {(['connected', 'candidate', 'stale', 'failed'] as const).map(
                  (status) => (
                    <SelectItem key={status} value={status}>
                      {t(`status.${status}`)}
                    </SelectItem>
                  ),
                )}
              </SelectContent>
            </Select>
            <div className='flex flex-wrap gap-1.5'>
              <StatusBadge dot tone='success'>
                {t('onlineCount', {
                  count: scope.matches.filter(
                    ({ status }) => status === 'online',
                  ).length,
                })}
              </StatusBadge>
              <StatusBadge tone='neutral'>
                {t('connectedCount', {
                  count: observed.filter(({ status }) => status === 'connected')
                    .length,
                })}
              </StatusBadge>
              <StatusBadge dot tone='warning'>
                {t('pendingCount', { count: pending })}
              </StatusBadge>
            </div>
            {view === 'graph' && (
              <div
                className='ml-auto flex items-center gap-0.5 rounded-md bg-muted p-0.5'
                role='group'
                aria-label={t('rtt')}
              >
                {[false, true].map((showAll) => (
                  <Button
                    key={String(showAll)}
                    variant={showAllLatency === showAll ? 'outline' : 'ghost'}
                    size='sm'
                    className='h-7 px-2 text-xs'
                    onClick={() => setShowAllLatency(showAll)}
                    aria-pressed={showAllLatency === showAll}
                  >
                    {t(showAll ? 'allLatency' : 'focusLatency')}
                  </Button>
                ))}
              </div>
            )}
          </div>
          <TabsContent
            value='graph'
            className='min-h-0 data-[state=active]:flex data-[state=active]:flex-col'
          >
            <div className='grid min-h-0 flex-1 content-start gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(15rem,18rem)] lg:grid-rows-[minmax(0,1fr)]'>
              <section
                aria-label={t('graph')}
                className='flex min-h-80 min-w-0 flex-col overflow-hidden rounded-lg border border-dashed bg-card'
              >
                {scope.matches.length ? (
                  <>
                    <div className='relative min-h-0 flex-1'>
                      <TopologyGraph
                        inventory={inventory}
                        visibleIds={scope.graphIds}
                        links={scope.links}
                        names={names}
                        selectedId={selected?.id}
                        selectedLinkId={selectedLink?.id}
                        showAllLatency={showAllLatency}
                        onClearSelection={clearSelection}
                        onSelectNode={selectNode}
                        onSelectLink={selectLink}
                      />
                    </div>
                    <div className='flex shrink-0 flex-wrap justify-end gap-x-3 gap-y-1 border-t border-dashed px-3 py-2 text-xs text-muted-foreground'>
                      {legend.map(([style, label]) => (
                        <span
                          key={label}
                          className='inline-flex items-center gap-1.5'
                        >
                          <span
                            className={cn('w-4', style)}
                            aria-hidden='true'
                          />
                          {label}
                        </span>
                      ))}
                    </div>
                  </>
                ) : (
                  <div className='grid flex-1 place-items-center p-3'>
                    {empty}
                  </div>
                )}
              </section>
              {inspection || (
                <aside className='hidden rounded-lg border border-dashed p-4 text-sm text-muted-foreground lg:block'>
                  {t('selectToInspect')}
                </aside>
              )}
            </div>
          </TabsContent>
          {view !== 'graph' && (
            <div
              className={cn(
                'grid min-w-0 items-start gap-3',
                inspectionId &&
                  'lg:grid-cols-[minmax(0,1fr)_minmax(17rem,20rem)]',
              )}
            >
              <div className='min-w-0'>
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
              {inspection}
            </div>
          )}
        </Tabs>
      )}
    </PageContainer>
  );
}
