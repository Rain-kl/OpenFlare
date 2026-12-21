'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'next/navigation';
import {
  Cable,
  Maximize,
  Minimize,
  Network,
  Server,
  Workflow,
} from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { useIsMobile } from '@/hooks/use-mobile';
import { topologyLayout, graphLinks, type GraphMode } from './topology-layout';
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

import { TopologyToolbar } from './topology-toolbar';
import { topologyLinkNodes } from './topology-display';
import { TopologyGraph } from './topology-graph';
import { TopologyInspector } from './topology-inspector';
import { TopologyLinkTable, TopologyNodeTable } from './topology-tables';

function category(link: TopologyLink) {
  if (link.protocol === 'heartbeat' && link.status === 'connected')
    return 'heartbeat';
  return link.status === 'candidate' || link.status === 'stale'
    ? 'unverifiedLinks'
    : link.status;
}
export function TopologyWorkspace() {
  const t = useTranslations('networkTopology');
  const selectedId = useSearchParams().get('node') ?? undefined;
  const [selectedLinkId, setSelectedLinkId] = useState<string>();
  const [search, setSearch] = useState('');
  const [kind, setKind] = useState('all');
  const [view, setView] = useState('graph');
  const [linkStatus, setLinkStatus] = useState('all');
  const [showLatency, setShowLatency] = useState(true);
  const [mode, setMode] = useState<GraphMode>('layered');
  const [expanded, setExpanded] = useState(false);
  const [focusOnly, setFocusOnly] = useState(false);
  const mobile = useIsMobile();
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
    const all = links.filter((link) =>
      topologyLinkNodes(link).some((id) => matchedIds.has(id)),
    );
    const scopedLinks = all.filter(
      (link) =>
        linkStatus === 'all' ||
        category(link) === linkStatus ||
        ((linkStatus === 'candidate' || linkStatus === 'stale') &&
          link.status === linkStatus),
    );
    const graphIds = new Set(matchedIds);
    for (const link of scopedLinks)
      for (const id of topologyLinkNodes(link)) graphIds.add(id);
    return { matches, graphIds, all, links: scopedLinks };
  }, [inventory, links, filter, kind, linkStatus, snapshot]);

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
    setFocusOnly(false);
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
    setFocusOnly(false);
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
    clearSelection();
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
          ? 'min-h-0 overflow-y-auto overscroll-contain border-dashed max-lg:absolute max-lg:inset-x-0 max-lg:bottom-0 max-lg:z-20 max-lg:max-h-[52%]'
          : 'scroll-mt-5 border-dashed',
      )}
    >
      <TopologyInspector
        focusOnly={focusOnly}
        onToggleFocus={
          view === 'graph' ? () => setFocusOnly(!focusOnly) : undefined
        }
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

  const positions = useMemo(
    () => topologyLayout(inventory, mobile),
    [inventory, mobile],
  );
  useEffect(() => {
    if (!expanded || inspectionId) return;
    const exit = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented) setExpanded(false);
    };
    window.addEventListener('keydown', exit);
    return () => window.removeEventListener('keydown', exit);
  }, [expanded, inspectionId]);
  const filtered = !!filter || kind !== 'all' || linkStatus !== 'all';
  const drawn = useMemo(() => {
    if (selectedLink) return [selectedLink];
    if (selected)
      return links.filter((l) => topologyLinkNodes(l).includes(selected.id));
    return filtered
      ? scope.links
      : graphLinks(scope.links, inventory, positions, mode);
  }, [
    selected,
    selectedLink,
    links,
    scope,
    inventory,
    positions,
    mode,
    filtered,
  ]);
  const relatedIds = useMemo(() => {
    if (!inspectionId && !filtered && (mode === 'layered' || mode === 'all'))
      return;
    const ids = new Set(drawn.flatMap(topologyLinkNodes));
    if (selected) ids.add(selected.id);
    if (!inspectionId && linkStatus === 'all' && filtered)
      for (const n of scope.matches) ids.add(n.id);
    return ids;
  }, [inspectionId, filtered, mode, drawn, selected, linkStatus, scope]);
  const visibleIds =
    inspectionId && relatedIds
      ? focusOnly && selected
        ? relatedIds
        : new Set(inventory.map((n) => n.id))
      : scope.graphIds;
  const legend = [
    ['connected', 'border-t-2 border-success', t('status.connected')],
    [
      'unverifiedLinks',
      'border-t-2 border-dashed border-warning',
      t('unverifiedLinks'),
    ],
    [
      'heartbeat',
      'border-t border-dashed border-muted-foreground',
      t('heartbeat'),
    ],
    [
      'failed',
      'border-t-2 border-dashed border-destructive',
      t('status.failed'),
    ],
  ];
  const changeStatus = (value: string) => {
    clearSelection();
    setLinkStatus(value);
  };
  const toolbar = (
    <TopologyToolbar
      graph={view === 'graph'}
      search={search}
      kind={kind}
      linkStatus={linkStatus}
      mode={mode}
      showLatency={showLatency}
      onSearch={(value) => {
        clearSelection();
        setSearch(value);
      }}
      onKind={(value) => {
        clearSelection();
        setKind(value);
      }}
      onStatus={changeStatus}
      onReset={resetFilters}
      onMode={(value) => {
        resetFilters();
        setMode(value);
      }}
      onToggleLatency={() => setShowLatency(!showLatency)}
    />
  );
  return (
    <PageContainer
      compact
      fillViewport={view === 'graph'}
      className={cn(
        'gap-2',
        expanded && 'fixed inset-0 z-40 overflow-auto bg-background p-3',
      )}
    >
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
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
            <PageHeader icon={Workflow} title={t('title')} />
            <TabsList
              ref={tabs}
              aria-label={t('views')}
              className='max-w-full justify-start overflow-x-auto max-md:order-last max-md:w-full [&_svg]:hidden md:[&_svg]:block'
            >
              <TabsTrigger value='graph' data-testid='topology-graph'>
                <Workflow />
                {t('graph')}
              </TabsTrigger>
              <TabsTrigger value='nodes' data-testid='topology-nodes'>
                <Server />
                {t('nodeTabCount', { count: scope.matches.length })}
              </TabsTrigger>
              <TabsTrigger value='links' data-testid='topology-links'>
                <Cable />
                {t('linkTabCount', { count: scope.links.length })}
              </TabsTrigger>
            </TabsList>
            <div className='flex items-center gap-1'>
              <StatusBadge dot tone={disconnected ? 'warning' : 'success'}>
                {!disconnected && t('live')}{' '}
                <time
                  className='hidden tabular-nums xl:inline'
                  dateTime={snapshot.captured_at}
                >
                  {formatDateTime(snapshot.captured_at)}
                </time>
              </StatusBadge>
              <Button
                variant='ghost'
                size='icon-sm'
                title={t(expanded ? 'exitFullscreen' : 'fullscreen')}
                aria-label={t(expanded ? 'exitFullscreen' : 'fullscreen')}
                data-testid='topology-expand'
                onClick={() => setExpanded(!expanded)}
              >
                {expanded ? <Minimize /> : <Maximize />}
              </Button>
            </div>
          </div>
          <TabsContent
            value='graph'
            className='min-h-0 data-[state=active]:flex data-[state=active]:flex-col'
          >
            <div
              className={cn(
                'relative grid min-h-0 flex-1 grid-rows-[minmax(0,1fr)] gap-2',
                inspectionId &&
                  'lg:grid-cols-[minmax(0,1fr)_minmax(17rem,20rem)]',
              )}
            >
              <section
                aria-label={t('graph')}
                className='flex min-h-80 min-w-0 flex-col overflow-hidden rounded-lg border border-dashed bg-card'
              >
                <div className='relative min-h-0 flex-1'>
                  {toolbar}
                  {scope.matches.length || inspectionId ? (
                    <TopologyGraph
                      inventory={inventory}
                      visibleIds={visibleIds}
                      relatedIds={relatedIds}
                      positions={positions}
                      mobile={mobile}
                      links={drawn}
                      names={names}
                      selectedId={selected?.id}
                      selectedLinkId={selectedLink?.id}
                      showLatency={showLatency}
                      onClearSelection={clearSelection}
                      onSelectNode={selectNode}
                      onSelectLink={selectLink}
                    />
                  ) : (
                    <div className='grid h-full place-items-center p-3'>
                      {empty}
                    </div>
                  )}
                </div>
                <div className='flex shrink-0 flex-wrap items-center gap-x-1 border-t border-dashed p-1 text-xs text-muted-foreground'>
                  {legend.map(([value, style, label]) => {
                    const count = scope.all.filter(
                      (l) => category(l) === value,
                    ).length;
                    if (!count && linkStatus !== value) return null;
                    return (
                      <Button
                        key={value}
                        variant='ghost'
                        size='xs'
                        className='aria-pressed:bg-muted aria-pressed:text-foreground'
                        aria-pressed={linkStatus === value}
                        onClick={() =>
                          changeStatus(linkStatus === value ? 'all' : value)
                        }
                      >
                        <span className={cn('w-5', style)} aria-hidden='true' />
                        {label} {count}
                      </Button>
                    );
                  })}
                  <span className='ml-auto px-2 py-1 tabular-nums'>
                    {t('onlineCount', {
                      count: scope.matches.filter((n) => n.status === 'online')
                        .length,
                    })}{' '}
                    ·{' '}
                    {t('displayed', {
                      count: drawn.length,
                      total: links.length,
                    })}
                  </span>
                </div>
              </section>
              {inspection}
            </div>
          </TabsContent>
          {view !== 'graph' && <div className='flex'>{toolbar}</div>}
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
