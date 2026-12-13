import { ArrowUpRight, X } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import { KeyValueGrid } from '@/components/common';
import { Button } from '@/components/ui/button';
import type {
  NetToolsProbeTaskState,
  TopologyLink,
  TopologyNode,
} from '@/lib/services/openflare';
import { cn, formatDateTime } from '@/lib/utils';

import { TopologyDiagnostics } from './topology-diagnostics';
import {
  nodeDetailHref,
  TopologyAccess,
  topologyPath,
  topologyProtocol,
  topologyRtt,
  TopologyStatus,
} from './topology-display';

export function TopologyInspector({
  node,
  link,
  names,
  nodes,
  onSelectNode,
  onMeasured,
  onClose,
}: {
  node?: TopologyNode;
  link?: TopologyLink;
  names: ReadonlyMap<string, string>;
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

  return (
    <>
      <div className='flex items-start justify-between gap-2 border-b border-dashed px-4 py-3'>
        <div className='min-w-0 space-y-1.5'>
          <p className='text-xs text-muted-foreground'>{subtitle}</p>
          <h2 className='text-base font-semibold wrap-anywhere'>{name}</h2>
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
        {status && <TopologyStatus status={status} />}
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
              {(node.region || group) && (
                <p className='text-xs text-muted-foreground wrap-anywhere'>
                  {[node.region, group].filter(Boolean).join(' · ')}
                </p>
              )}
              {node.last_seen_at && (
                <time
                  dateTime={node.last_seen_at}
                  className='block text-xs tabular-nums text-muted-foreground'
                >
                  {t('heartbeatTime', {
                    time: formatDateTime(node.last_seen_at),
                  })}
                </time>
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
              {node.kind !== 'controller' && (
                <TopologyDiagnostics
                  key={node.id}
                  target={node}
                  nodes={nodes}
                  onMeasured={onMeasured}
                />
              )}
            </>
          )
        )}
      </div>
    </>
  );
}
