import type { TopologyNode } from '@/lib/services/openflare';

const card = { width: 188, height: 60 };
const groupWidth = 362;
const groupGap = 76;

export function topologyLayout(
  nodes: TopologyNode[],
  labels: { untagged: string; endpoints: string },
) {
  const byTag = new Map<number, { title: string; members: TopologyNode[] }>();
  const endpoints: TopologyNode[] = [];
  const controllers: TopologyNode[] = [];
  for (const node of nodes) {
    if (node.kind === 'controller') {
      controllers.push(node);
    } else if (node.kind !== 'edge') {
      endpoints.push(node);
    } else {
      // One card per node; prefer its assigned region, then its first label.
      const tag =
        node.tags?.find(({ kind }) => kind === 'region') ?? node.tags?.[0];
      const id = tag?.tag_id ?? 0;
      const group = byTag.get(id);
      if (group) group.members.push(node);
      else
        byTag.set(id, { title: tag?.name ?? labels.untagged, members: [node] });
    }
  }
  const groups = [...byTag.entries()].sort(
    ([a], [b]) => (a || Infinity) - (b || Infinity),
  );
  const columns = Math.min(3, Math.max(2, groups.length));
  const width = columns * groupWidth + (columns - 1) * groupGap;
  const positions = new Map<
    string,
    { x: number; y: number; width: number; height: number }
  >();
  const bounds: {
    id: string;
    title: string;
    x: number;
    y: number;
    width: number;
    height: number;
  }[] = [];
  for (const node of controllers) {
    positions.set(node.id, { x: (width - card.width) / 2, y: 0, ...card });
  }
  let y = controllers.length ? 108 : 0;
  for (let start = 0; start < groups.length; start += columns) {
    const row = groups.slice(start, start + columns);
    const height =
      44 + Math.max(...row.map(([, group]) => group.members.length)) * 100;
    row.forEach(([id, group], column) => {
      const x =
        (width - row.length * groupWidth - (row.length - 1) * groupGap) / 2 +
        column * (groupWidth + groupGap);
      bounds.push({
        id: `tag:${id}`,
        title: group.title,
        x,
        y,
        width: groupWidth,
        height,
      });
      group.members.forEach((node, index) => {
        positions.set(node.id, {
          x: x + (groupWidth - card.width) / 2,
          y: y + 34 + index * 100,
          ...card,
        });
      });
    });
    y += height + 50;
  }
  if (endpoints.length) {
    const perRow = Math.min(
      Math.max(2, Math.floor(width / (card.width + 10))),
      endpoints.length,
    );
    bounds.push({
      id: 'endpoints',
      title: labels.endpoints,
      x: 0,
      y,
      width,
      height: 38 + Math.ceil(endpoints.length / perRow) * 82,
    });
    const pitch = width / perRow;
    endpoints.forEach((node, index) => {
      positions.set(node.id, {
        x: ((index % perRow) + 0.5) * pitch - card.width / 2,
        y: y + 34 + Math.floor(index / perRow) * 82,
        ...card,
      });
    });
  }
  return { positions, bounds };
}
