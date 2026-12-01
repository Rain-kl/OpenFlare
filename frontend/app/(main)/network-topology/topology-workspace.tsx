'use client';

import { useEffect, useMemo, useState } from 'react';
import Link from 'next/link';
import { useSearchParams } from 'next/navigation';
import { ArrowUpRight, Link2, Network, Workflow } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  NetworkToolsService,
  type NetworkTopologySnapshot,
  type NetToolsProbeTaskState,
  type TopologyLink,
  type TopologyNode,
} from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

import { TopologyDiagnostics } from './topology-diagnostics';
import {
  accessTone,
  isComputeUnhealthyAccess,
  nodeDetailHref,
  nodeKinds,
  statusTone,
} from './topology-display';
import { TopologyGraph } from './topology-graph';

export function TopologyWorkspace() {
  const t = useTranslations('networkTopology');
  const selectedId = useSearchParams().get('node') ?? undefined;
  const [selectedLinkId, setSelectedLinkId] = useState<string>();
  const [search, setSearch] = useState('');
  const [kind, setKind] = useState('all');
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
  const detailHref = selected && nodeDetailHref(selected);
  const selectedLink = links.find((link) => link.id === selectedLinkId);
  const firstUnhealthyCompute = inventory.find(
    (node) => node.kind === 'compute' && isComputeUnhealthyAccess(node.access),
  );
  const filter = search.trim().toLocaleLowerCase();
  const visible = useMemo(
    () =>
      inventory.filter(
        (node) =>
          (kind === 'all' || node.kind === kind) &&
          [node.name, node.group, node.region, node.address, node.node_id].some(
            (value) => value?.toLocaleLowerCase().includes(filter),
          ),
      ),
    [inventory, filter, kind],
  );
  const selectNode = (id?: string) => {
    setSelectedLinkId(undefined);
    const url = new URL(window.location.href);
    if ((url.searchParams.get('node') ?? undefined) === id) return;
    if (id) url.searchParams.set('node', id);
    else url.searchParams.delete('node');
    window.history.replaceState(null, '', url);
  };
  const selectLink = (id: string) => {
    selectNode();
    setSelectedLinkId(id);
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
        id: `${task.task_id}:${sample.path_kind ?? 'direct'}:${sample.relay_id ?? 0}:${index}`,
        source: source.id,
        target: target.id,
        protocol:
          sample.path_kind === 'local_unix'
            ? 'unix'
            : sample.path_kind === 'relay' || sample.relay_id
              ? 'relay'
              : 'direct',
        status: sample.outcome === 'connected' ? 'connected' : 'failed',
        rtt_ms: sample.rtt_ms,
        observed_at: observedAt,
        via: sample.relay_id ? `relay:${sample.relay_id}` : undefined,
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
    setMeasured(samples);
    selectLink(
      samples.find((link) => link.status === 'connected')?.id ?? samples[0].id,
    );
  };

  return (
    <PageContainer>
      <PageHeader
        title={t('title')}
        icon={Workflow}
        actions={
          snapshot && (
            <span className='text-xs text-muted-foreground'>
              {t('snapshotTime', {
                time: formatDateTime(snapshot.captured_at),
              })}
            </span>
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
        <div className='grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_19rem]'>
          <Tabs defaultValue='graph' className='min-w-0 gap-3'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div className='flex min-w-0 flex-wrap items-center gap-2'>
                <SearchInput
                  value={search}
                  onValueChange={setSearch}
                  aria-label={t('search')}
                  placeholder={t('search')}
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
              <TabsList>
                <TabsTrigger value='graph'>{t('graph')}</TabsTrigger>
                <TabsTrigger value='list'>{t('list')}</TabsTrigger>
              </TabsList>
            </div>
            <TabsContent value='graph' className='space-y-2'>
              {visible.length ? (
                <>
                  <TopologyGraph
                    inventory={visible}
                    links={links}
                    selectedId={selected?.id}
                    selectedLinkId={selectedLink?.id}
                    onClearSelection={() => selectNode()}
                    onSelectNode={selectNode}
                    onSelectLink={selectLink}
                  />
                  <div className='flex flex-wrap items-center gap-x-4 gap-y-1 px-1 text-xs text-muted-foreground'>
                    <span className='inline-flex items-center gap-1.5'>
                      <span
                        className='w-5 border-t-2 border-success'
                        aria-hidden='true'
                      />
                      {t('status.connected')}
                    </span>
                    <span className='inline-flex items-center gap-1.5'>
                      <span
                        className='w-5 border-t-2 border-dashed border-muted-foreground'
                        aria-hidden='true'
                      />
                      {t('unverifiedLinks')}
                    </span>
                    <span className='inline-flex items-center gap-1.5'>
                      <span
                        className='w-5 border-t border-muted-foreground'
                        aria-hidden='true'
                      />
                      {t('heartbeat')}
                    </span>
                    <span className='ml-auto tabular-nums'>
                      {t('nodeCount', { count: visible.length })}
                    </span>
                  </div>
                </>
              ) : (
                <EmptyStateWithBorder
                  icon={Network}
                  description={t(inventory.length ? 'noMatches' : 'empty')}
                />
              )}
            </TabsContent>
            <TabsContent value='list'>
              {visible.length ? (
                <DataTableFrame>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('node')}</TableHead>
                        <TableHead>{t('filterKind')}</TableHead>
                        <TableHead>{t('nodeState')}</TableHead>
                        <TableHead>{t('accessPath')}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {visible.map((item) => (
                        <TableRow
                          key={item.id}
                          data-state={
                            item.id === selected?.id ? 'selected' : undefined
                          }
                        >
                          <TableCell>
                            <Button
                              variant='link'
                              size='sm'
                              className='h-auto p-0'
                              onClick={() => selectNode(item.id)}
                            >
                              {item.name}
                            </Button>
                          </TableCell>
                          <TableCell>{t(`kind.${item.kind}`)}</TableCell>
                          <TableCell>
                            <NodeStatus status={item.status} />
                          </TableCell>
                          <TableCell>
                            {item.access ? (
                              <StatusBadge tone={accessTone(item.access)}>
                                {t.has(`access.${item.access}`)
                                  ? t(`access.${item.access}`)
                                  : item.access}
                              </StatusBadge>
                            ) : (
                              '—'
                            )}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </DataTableFrame>
              ) : (
                <EmptyStateWithBorder
                  icon={Network}
                  description={t(inventory.length ? 'noMatches' : 'empty')}
                />
              )}
            </TabsContent>
          </Tabs>
          <aside
            className='min-w-0 space-y-4 rounded-lg border border-dashed p-4'
            aria-label={t('inspect')}
          >
            {selectedLink ? (
              <div className='space-y-3'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <h2 className='text-sm font-semibold'>
                    {t('linkObservation')}
                  </h2>
                  <NodeStatus status={selectedLink.status} />
                </div>
                <p className='text-sm wrap-anywhere'>
                  {(selectedLink.target.startsWith('relay:') &&
                  selectedLink.protocol === 'relay'
                    ? [
                        selectedLink.source,
                        selectedLink.target,
                        selectedLink.via,
                      ]
                    : [
                        selectedLink.source,
                        selectedLink.via,
                        selectedLink.target,
                      ]
                  )
                    .flatMap(
                      (id) =>
                        inventory.find((node) => node.id === id)?.name ?? [],
                    )
                    .join(' → ')}
                </p>
                <p className='text-xs tabular-nums text-muted-foreground'>
                  {selectedLink.protocol === 'heartbeat'
                    ? t('heartbeat')
                    : selectedLink.protocol.toUpperCase()}
                  {selectedLink.rtt_ms != null &&
                    ` · ${t('milliseconds', { value: Number(selectedLink.rtt_ms.toFixed(1)) })}`}
                </p>
                {selectedLink.diagnostic_code &&
                  selectedLink.diagnostic_code !== 'ok' &&
                  t.has(`diagnostic.${selectedLink.diagnostic_code}`) && (
                    <p
                      className={
                        selectedLink.diagnostic_code === 'executor_not_ready'
                          ? 'text-xs text-warning'
                          : 'text-xs text-destructive'
                      }
                    >
                      {t(`diagnostic.${selectedLink.diagnostic_code}`)}
                    </p>
                  )}
                {selectedLink.detail && (
                  <p className='text-xs text-muted-foreground wrap-anywhere'>
                    {selectedLink.detail}
                  </p>
                )}
                {selectedLink.observed_at && (
                  <p className='text-xs text-muted-foreground'>
                    {formatDateTime(selectedLink.observed_at)}
                  </p>
                )}
                <div className='flex flex-wrap gap-2'>
                  <Button
                    variant='outline'
                    size='sm'
                    onClick={() => selectNode(selectedLink.target)}
                  >
                    {t('inspectTarget')}
                  </Button>
                  {selectedLink.tunnel_id && (
                    <Button variant='link' size='sm' asChild>
                      <Link
                        href={`/tunnels/detail?id=${selectedLink.tunnel_id}`}
                        prefetch={false}
                      >
                        {t('openTunnel')}
                      </Link>
                    </Button>
                  )}
                </div>
              </div>
            ) : selected ? (
              <>
                <div className='space-y-2'>
                  <p className='text-xs text-muted-foreground'>
                    {t(`kind.${selected.kind}`)}
                  </p>
                  <h2 className='text-lg font-semibold wrap-anywhere'>
                    {selected.name}
                  </h2>
                  <NodeStatus status={selected.status} />
                  {(selected.region || selected.group) && (
                    <p className='text-xs text-muted-foreground wrap-anywhere'>
                      {[selected.region, selected.group]
                        .filter(Boolean)
                        .join(' · ')}
                    </p>
                  )}
                  {selected.last_seen_at && (
                    <p className='text-xs text-muted-foreground'>
                      {t('heartbeatTime', {
                        time: formatDateTime(selected.last_seen_at),
                      })}
                    </p>
                  )}
                  {selected.access && (
                    <div className='space-y-1.5 border-t border-dashed pt-3'>
                      <p className='text-xs text-muted-foreground'>
                        {t('accessPath')}
                      </p>
                      <StatusBadge tone={accessTone(selected.access)}>
                        {t.has(`access.${selected.access}`)
                          ? t(`access.${selected.access}`)
                          : selected.access}
                      </StatusBadge>
                      {selected.diagnostic_code &&
                        selected.diagnostic_code !== 'ok' &&
                        t.has(`diagnosticHint.${selected.diagnostic_code}`) && (
                          <p className='text-xs leading-relaxed text-muted-foreground'>
                            {t(`diagnosticHint.${selected.diagnostic_code}`)}
                          </p>
                        )}
                    </div>
                  )}
                  {detailHref && (
                    <Link
                      href={detailHref}
                      prefetch={false}
                      className='inline-flex items-center gap-1 text-xs text-primary underline-offset-4 hover:underline'
                    >
                      {t('openNode')}{' '}
                      <ArrowUpRight className='size-3' aria-hidden='true' />
                    </Link>
                  )}
                </div>
                {selected.kind !== 'controller' && (
                  <TopologyDiagnostics
                    key={selected.id}
                    target={selected}
                    nodes={inventory}
                    onMeasured={selectMeasurement}
                  />
                )}
              </>
            ) : (
              <div className='space-y-2'>
                <Link2
                  className='size-4 text-muted-foreground'
                  aria-hidden='true'
                />
                <h2 className='text-sm font-semibold'>{t('inspect')}</h2>
                <p className='text-sm leading-relaxed text-muted-foreground'>
                  {t('inspectHint')}
                </p>
                {firstUnhealthyCompute && (
                  <Button
                    variant='outline'
                    size='sm'
                    className='w-full'
                    onClick={() => selectNode(firstUnhealthyCompute.id)}
                  >
                    {t('inspectUnconnectedCompute')}
                  </Button>
                )}
              </div>
            )}
          </aside>
        </div>
      )}
    </PageContainer>
  );
}

function NodeStatus({ status }: { status: string }) {
  const t = useTranslations('networkTopology');
  return (
    <StatusBadge tone={statusTone(status)}>
      {t.has(`status.${status}`) ? t(`status.${status}`) : status}
    </StatusBadge>
  );
}
