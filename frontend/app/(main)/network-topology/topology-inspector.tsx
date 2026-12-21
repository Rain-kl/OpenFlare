import { useState } from 'react';
import { ArrowRight, ArrowUpRight, Focus, X } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import { KeyValueGrid, Sensitive, StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import type {
  NetToolsProbeTaskState,
  TopologyLink,
  TopologyNode,
} from '@/lib/services/openflare';
import { cn, formatDateTime } from '@/lib/utils';

import { TopologyDiagnostics } from './topology-diagnostics';
import {
  TopologyDevice,
  nodeDetailHref,
  TopologyAccess,
  topologyPath,
  topologyLinkNodes,
  statusTone,
  topologyProtocol,
  topologyRtt,
  TopologyStatus,
} from './topology-display';

export function TopologyInspector({
  focusOnly,
  onToggleFocus,
  node,
  link,
  names,
  links,
  nodes,
  capturedAt,
  onSelectLink,
  onSelectNode,
  onMeasured,
  onClose,
}: {
  focusOnly: boolean;
  onToggleFocus?: () => void;
  node?: TopologyNode;
  link?: TopologyLink;
  names: ReadonlyMap<string, string>;
  links: TopologyLink[];
  capturedAt?: string;
  onSelectLink: (id: string) => void;
  nodes: TopologyNode[];
  onSelectNode: (id: string) => void;
  onMeasured: (
    source: TopologyNode,
    target: TopologyNode,
    task: NetToolsProbeTaskState,
  ) => void;
  onClose: () => void;
}) {
  const t = useTranslations('networkTopology');
  const ui = useTranslations('runtime');
  const status = link?.status ?? node?.status;
  const name = link ? topologyPath(link, names) : node?.name;
  const subtitle = link ? t('linkObservation') : node && t(`kind.${node.kind}`);
  const group = node?.group !== node?.name ? node?.group : undefined;
  const detailHref = node && nodeDetailHref(node);
  const code = link?.diagnostic_code ?? node?.diagnostic_code;
  const related = node
    ? links.filter(
        (item) =>
          item.protocol !== 'heartbeat' &&
          topologyLinkNodes(item).includes(node.id),
      )
    : [];
  const connected = related.filter((item) => item.status === 'connected');
  const samples = connected.flatMap((item) =>
    item.rtt_ms == null ? [] : [item.rtt_ms],
  );
  const avgRtt = samples.length
    ? samples.reduce((a, b) => a + b, 0) / samples.length
    : undefined;
  const seenSeconds =
    node?.last_seen_at && capturedAt
      ? Math.max(
          0,
          Math.floor(
            (Date.parse(capturedAt) - Date.parse(node.last_seen_at)) / 1000,
          ),
        )
      : undefined;

  return (
    <>
      <div className='flex items-start justify-between gap-2 border-b border-dashed px-4 py-3'>
        {node && (
          <div className='size-14 shrink-0'>
            <TopologyDevice kind={node.kind} />
          </div>
        )}
        <div className='min-w-0 flex-1 space-y-1.5'>
          <p className='text-xs text-muted-foreground'>{subtitle}</p>
          <h2 className='text-base font-semibold wrap-anywhere'>{name}</h2>
          <div className='flex flex-wrap items-center gap-1.5'>
            {status && <TopologyStatus status={status} />}
            {(node?.region || group) && (
              <StatusBadge tone='neutral'>
                {[node?.region, group].filter(Boolean).join(' · ')}
              </StatusBadge>
            )}
            {node?.tags?.map((tag) => (
              <StatusBadge key={tag.tag_id} tone='neutral'>
                {tag.name}
              </StatusBadge>
            ))}
          </div>
        </div>
        <Button
          variant='ghost'
          size='icon'
          className='size-8 shrink-0'
          aria-label={ui('ui_closeLabel')}
          onClick={onClose}
        >
          <X className='size-4' aria-hidden='true' />
        </Button>
      </div>
      <div className='space-y-4 p-4'>
        {link ? (
          <>
            <KeyValueGrid
              dashed={false}
              className='grid-cols-2 gap-1 [&>div]:bg-muted/35 [&>div:last-child]:col-span-2'
              items={[
                {
                  label: t('protocol'),
                  value: topologyProtocol(t, link.protocol) || '—',
                },
                {
                  label: t('rtt'),
                  value: topologyRtt(t, link.rtt_ms),
                  mono: true,
                },
                {
                  label: t('observedAt'),
                  value: link.observed_at ? (
                    <time dateTime={link.observed_at}>
                      {formatDateTime(link.observed_at)}
                    </time>
                  ) : (
                    '—'
                  ),
                  fullWidth: true,
                },
              ]}
            />
            {code && code !== 'ok' && t.has(`diagnostic.${code}`) && (
              <p
                className={cn(
                  'text-xs',
                  code === 'executor_not_ready'
                    ? 'text-warning'
                    : 'text-destructive',
                )}
              >
                {t(`diagnostic.${code}`)}
              </p>
            )}
            {link.detail && (
              <p className='text-xs text-muted-foreground wrap-anywhere'>
                {link.detail}
              </p>
            )}
            <div className='flex flex-wrap items-center gap-2'>
              <Button
                variant='outline'
                size='sm'
                onClick={() => onSelectNode(link.target)}
              >
                {t('inspectTarget')}
              </Button>
              {link.tunnel_id && (
                <Button variant='link' size='sm' className='px-0' asChild>
                  <Link
                    href={`/tunnels/detail?id=${link.tunnel_id}`}
                    prefetch={false}
                  >
                    {t('openTunnel')}
                  </Link>
                </Button>
              )}
            </div>
          </>
        ) : (
          node && (
            <>
              <KeyValueGrid
                dashed={false}
                className='grid-cols-2 gap-1.5 [&>div]:bg-muted/40'
                items={[
                  {
                    label: t('publicAddress'),
                    value: <Sensitive fallback='—'>{node.address}</Sensitive>,
                    mono: true,
                  },
                  {
                    label: t('lastHeartbeat'),
                    value:
                      node.last_seen_at &&
                      seenSeconds !== undefined &&
                      seenSeconds < 60 ? (
                        <time
                          dateTime={node.last_seen_at}
                          title={formatDateTime(node.last_seen_at)}
                        >
                          {t('secondsAgo', { seconds: seenSeconds })}
                        </time>
                      ) : node.last_seen_at ? (
                        <time dateTime={node.last_seen_at}>
                          {formatDateTime(node.last_seen_at)}
                        </time>
                      ) : (
                        '—'
                      ),
                  },
                  {
                    label: t('activeLinks'),
                    value: t('connectedRatio', {
                      connected: connected.length,
                      total: related.length,
                    }),
                  },
                  {
                    label: t('averageRtt'),
                    value: topologyRtt(t, avgRtt),
                    mono: true,
                  },
                ]}
              />
              {onToggleFocus && (
                <Button
                  size='sm'
                  variant='secondary'
                  aria-pressed={focusOnly}
                  className='w-full text-primary'
                  onClick={onToggleFocus}
                >
                  <Focus />
                  {t(focusOnly ? 'showNodes' : 'focusNodes')}
                </Button>
              )}
              {related.length > 0 && (
                <section>
                  <h3 className='mb-2 text-sm font-semibold'>
                    {t('relatedLinks', { count: related.length })}
                  </h3>
                  <ul className='max-h-56 space-y-1.5 overflow-y-auto overscroll-contain'>
                    {related.map((observation) => {
                      const otherId =
                        observation.source === node.id
                          ? observation.target
                          : observation.source;
                      const other = nodes.find((item) => item.id === otherId);
                      return (
                        <li key={observation.id}>
                          <button
                            type='button'
                            onClick={() => onSelectLink(observation.id)}
                            className='flex w-full items-center justify-between gap-2 rounded-md border border-dashed p-2 text-left hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring'
                          >
                            <div className='min-w-0'>
                              <span className='flex items-center gap-1 text-sm font-medium'>
                                <ArrowRight
                                  className='size-3 shrink-0'
                                  aria-hidden='true'
                                />
                                <span className='truncate'>
                                  {other?.name ?? otherId}
                                </span>
                              </span>
                              <span className='block truncate text-xs text-muted-foreground'>
                                {[
                                  other && t(`kind.${other.kind}`),
                                  topologyProtocol(t, observation.protocol),
                                ]
                                  .filter(Boolean)
                                  .join(' · ')}
                              </span>
                            </div>
                            {observation.rtt_ms != null ? (
                              <StatusBadge
                                tone={statusTone(observation.status)}
                              >
                                {topologyRtt(t, observation.rtt_ms)}
                              </StatusBadge>
                            ) : (
                              <TopologyStatus status={observation.status} />
                            )}
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              )}
              {node.access && (
                <div className='space-y-1.5'>
                  <p className='text-xs text-muted-foreground'>
                    {t('accessPath')}
                  </p>
                  <TopologyAccess access={node.access} />
                  {code && code !== 'ok' && t.has(`diagnosticHint.${code}`) && (
                    <p className='text-xs text-muted-foreground'>
                      {t(`diagnosticHint.${code}`)}
                    </p>
                  )}
                </div>
              )}
              {node.kind === 'edge' && node.status === 'online' ? (
                <EdgeLinkDiagnostics
                  key={node.id}
                  source={node}
                  nodes={nodes}
                  links={related}
                  onMeasured={onMeasured}
                />
              ) : (
                node.kind !== 'controller' && (
                  <TopologyDiagnostics
                    key={node.id}
                    target={node}
                    nodes={nodes}
                    onMeasured={onMeasured}
                  />
                )
              )}
              {detailHref && (
                <Link
                  href={detailHref}
                  prefetch={false}
                  className='inline-flex items-center gap-1 text-sm text-primary underline-offset-4 hover:underline'
                >
                  {t(node.kind === 'connector' ? 'openTunnel' : 'openNode')}
                  <ArrowUpRight className='size-3' aria-hidden='true' />
                </Link>
              )}
            </>
          )
        )}
      </div>
    </>
  );
}

function EdgeLinkDiagnostics({
  source,
  nodes,
  links,
  onMeasured,
}: {
  source: TopologyNode;
  nodes: TopologyNode[];
  links: TopologyLink[];
  onMeasured: (
    source: TopologyNode,
    target: TopologyNode,
    task: NetToolsProbeTaskState,
  ) => void;
}) {
  const t = useTranslations('networkTopology');
  const [targetId, setTargetId] = useState('');
  const neighbors = new Set(links.flatMap((link) => topologyLinkNodes(link)));
  const candidates = nodes.filter(
    (node) =>
      node.id !== source.id &&
      neighbors.has(node.id) &&
      (node.kind === 'compute' ||
        (node.kind === 'edge' && Boolean(node.address))),
  );
  const target = candidates.find(({ id }) => id === targetId) ?? candidates[0];
  if (!target)
    return (
      <TopologyDiagnostics
        key={source.id}
        target={source}
        nodes={nodes}
        onMeasured={onMeasured}
      />
    );
  return (
    <TopologyDiagnostics
      key={target.id}
      fixedSource={source}
      target={target}
      nodes={nodes}
      onMeasured={onMeasured}
    >
      <Select value={target.id} onValueChange={setTargetId}>
        <SelectTrigger aria-label={t('probeTarget')} className='w-full min-w-0'>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {candidates.map((node) => (
            <SelectItem key={node.id} value={node.id}>
              {node.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </TopologyDiagnostics>
  );
}
