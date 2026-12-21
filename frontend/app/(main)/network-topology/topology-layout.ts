import type { XYPosition } from '@xyflow/react';
import type { TopologyNode, TopologyLink } from '@/lib/services/openflare';

export const graphModes = ['layered', 'all', 'mesh', 'access'] as const;
export type GraphMode = (typeof graphModes)[number];

function tag(node: TopologyNode) {
  return (
    (node.tags?.find((item) => item.kind === 'region') ?? node.tags?.[0])
      ?.tag_id ?? Infinity
  );
}

// Always lay out the complete inventory. Filters and live RTT updates must
// neither move the user's nodes nor redefine which neighbors are adjacent.
export function topologyLayout(nodes: TopologyNode[], mobile = false) {
  const edges = nodes
    .filter((n) => n.kind === 'edge')
    .sort((a, b) => tag(a) - tag(b) || a.ref_id - b.ref_id);
  const endpoints = nodes
    .filter((n) => n.kind === 'compute' || n.kind === 'connector')
    .sort((a, b) =>
      a.kind === b.kind
        ? a.id.localeCompare(b.id)
        : a.kind === 'compute'
          ? -1
          : 1,
    );
  const positions = new Map<string, XYPosition>();
  for (const node of nodes)
    if (node.kind === 'controller') positions.set(node.id, { x: 0, y: 0 });
  if (mobile) {
    for (const [i, n] of edges.entries())
      positions.set(n.id, { x: -136, y: 120 + i * 132 });
    for (const [i, n] of endpoints.entries())
      positions.set(n.id, { x: 136, y: 186 + i * 132 });
  } else {
    const columns = Math.max(5, Math.ceil(Math.sqrt(nodes.length * 2)));
    function rows(items: TopologyNode[], start: number) {
      items.forEach((node, i) => {
        const row = Math.floor(i / columns);
        const count = Math.min(columns, items.length - row * columns);
        positions.set(node.id, {
          x: ((i % columns) - (count - 1) / 2) * 260,
          y: start + row * 255,
        });
      });
      return start + Math.ceil(items.length / columns) * 255;
    }
    rows(endpoints, rows(edges, 225));
  }
  return positions;
}

export function graphLinks(
  links: TopologyLink[],
  nodes: TopologyNode[],
  positions: Map<string, XYPosition>,
  mode: GraphMode,
) {
  if (mode === 'all') return links;
  const kinds = new Map(nodes.map((n) => [n.id, n.kind]));
  const peers = (l: TopologyLink) =>
    kinds.get(l.source) === 'edge' && kinds.get(l.target) === 'edge';
  if (mode === 'mesh') return links.filter(peers);
  if (mode === 'access')
    return links.filter((l) => l.protocol !== 'heartbeat' && !peers(l));
  // Keep adjacent peers, the two nearest observed paths per endpoint and
  // failures. A sparse inventory must not leave an observed endpoint isolated.
  const paths = new Map<string, { link: TopologyLink; distance: number }[]>();
  const visible = new Set<TopologyLink>();
  const nearest = new Map<string, { link: TopologyLink; distance: number }>();
  for (const link of links) {
    const a = positions.get(link.source),
      b = positions.get(link.target);
    if (!a || !b) continue;
    if (link.status === 'failed' || link.status === 'stale') visible.add(link);
    if (link.protocol === 'heartbeat') {
      if (kinds.get(link.target) === 'edge') visible.add(link);
      continue;
    }
    const distance = Math.hypot(a.x - b.x, a.y - b.y);
    if (peers(link)) {
      if (distance <= 260) visible.add(link);
      // Keep one real mesh route even if a peer has no adjacent neighbors.
      for (const id of [link.source, link.target]) {
        if (distance < (nearest.get(id)?.distance ?? Infinity))
          nearest.set(id, { link, distance });
      }
      continue;
    }
    const id = kinds.get(link.source) === 'edge' ? link.target : link.source;
    const group = paths.get(id) ?? [];
    group.push({ link, distance });
    paths.set(id, group);
  }
  for (const group of paths.values()) {
    group.sort((a, b) => a.distance - b.distance);
    for (const { link } of group.slice(0, 2)) visible.add(link);
  }
  for (const { link } of nearest.values()) visible.add(link);
  return links.filter(
    (link) =>
      visible.has(link) ||
      (link.protocol === 'heartbeat' && !paths.has(link.target)),
  );
}
