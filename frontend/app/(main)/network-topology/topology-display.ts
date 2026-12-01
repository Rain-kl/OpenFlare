import { Binary, Cpu, RadioTower, Server } from 'lucide-react';

import type { TopologyNode } from '@/lib/services/openflare';

export const nodeKinds = ['edge', 'relay', 'connector', 'compute'] as const;

export const nodeIcons = {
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

export function nodeDetailHref(node: TopologyNode) {
  const base = {
    edge: '/nodes/detail',
    compute: '/nodes/compute/detail',
    relay: '/tunnels/relays/detail',
    connector: '/tunnels/detail',
  }[node.kind];
  return `${base}?id=${node.ref_id}`;
}
