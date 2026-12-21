import Image from 'next/image';
import { useTranslations } from 'next-intl';

import { BrandMark, StatusBadge } from '@/components/common';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';

type Translate = ReturnType<typeof useTranslations<'networkTopology'>>;

export const nodeKinds = [
  'controller',
  'edge',
  'connector',
  'compute',
] as const;

export function statusTone(status: string) {
  if (status === 'online' || status === 'connected') return 'success';
  if (status === 'candidate' || status === 'draining' || status === 'stale') {
    return 'warning';
  }
  if (status === 'offline' || status === 'failed' || status === 'quarantined') {
    return 'destructive';
  }
  return 'neutral';
}

export function accessTone(access?: string) {
  if (access === 'verified_unix' || access === 'verified_edge_ingress') {
    return 'success';
  }
  if (access === 'candidate') return 'info';
  if (access === 'executor_not_ready') return 'warning';
  if (
    access === 'no_candidate_paths' ||
    access === 'connection_failed' ||
    access === 'auth_failed'
  ) {
    return 'destructive';
  }
  return 'neutral';
}

export function accessToneClass(access?: string) {
  const tone = accessTone(access);
  if (tone === 'success') return 'text-success';
  if (tone === 'warning') return 'text-warning';
  if (tone === 'destructive') return 'text-destructive';
  return 'text-muted-foreground';
}

export function TopologyStatus({ status }: { status: string }) {
  const t = useTranslations('networkTopology');
  return (
    <StatusBadge tone={statusTone(status)}>
      {t.has(`status.${status}`) ? t(`status.${status}`) : status}
    </StatusBadge>
  );
}

export function TopologyAccess({ access }: { access: string }) {
  const t = useTranslations('networkTopology');
  return (
    <StatusBadge tone={accessTone(access)}>
      {t.has(`access.${access}`) ? t(`access.${access}`) : access}
    </StatusBadge>
  );
}

export function topologyLinkNodes(link: TopologyLink) {
  return link.via
    ? [link.source, link.via, link.target]
    : [link.source, link.target];
}

export function topologyPath(
  link: TopologyLink,
  names: ReadonlyMap<string, string>,
) {
  return topologyLinkNodes(link)
    .map((id) => names.get(id) ?? id)
    .join(' → ');
}

export function topologyProtocol(t: Translate, protocol: string) {
  if (protocol === 'heartbeat') return t('heartbeat');
  return t.has(`pathKind.${protocol}`)
    ? t(`pathKind.${protocol}`)
    : protocol.toUpperCase();
}

export function topologyRtt(t: Translate, rtt?: number) {
  return rtt != null
    ? t('milliseconds', { value: Number(rtt.toFixed(1)) })
    : '—';
}

export function nodeDetailHref(node: TopologyNode) {
  if (node.kind === 'controller') return undefined;
  const base = {
    edge: '/nodes/detail',
    compute: '/nodes/compute/detail',
    connector: '/tunnels/detail',
  }[node.kind];
  return `${base}?id=${node.ref_id}`;
}

export function TopologyDevice({ kind }: { kind: TopologyNode['kind'] }) {
  return (
    <span className='relative block size-full' aria-hidden='true'>
      <Image
        loading='eager'
        unoptimized
        src={`/topology/${kind}.svg`}
        width={96}
        height={96}
        alt=''
        draggable={false}
        className='size-full'
      />
      {kind === 'controller' && (
        <BrandMark className='absolute top-[14%] left-[32%] h-[36%] bg-white! [transform:scaleY(.55)_rotate(-26deg)]' />
      )}
    </span>
  );
}
