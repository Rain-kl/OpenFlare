import { Binary, Cpu, RadioTower, Server, Workflow } from 'lucide-react';

import type { TopologyNode } from '@/lib/services/openflare';

export const nodeKinds = [
  'controller',
  'edge',
  'relay',
  'connector',
  'compute',
] as const;

export const nodeIcons = {
  controller: Workflow,
  edge: Server,
  relay: RadioTower,
  connector: Binary,
  compute: Cpu,
};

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
  if (
    access === 'verified_unix' ||
    access === 'verified_direct' ||
    access === 'verified_relay'
  ) {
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

export function isComputeUnhealthyAccess(access?: string) {
  return (
    access === 'no_candidate_paths' ||
    access === 'connection_failed' ||
    access === 'auth_failed' ||
    access === 'executor_not_ready'
  );
}

export function nodeDetailHref(node: TopologyNode) {
  if (node.kind === 'controller') return undefined;
  const base = {
    edge: '/nodes/detail',
    compute: '/nodes/compute/detail',
    relay: '/tunnels/relays/detail',
    connector: '/tunnels/detail',
  }[node.kind];
  return `${base}?id=${node.ref_id}`;
}
