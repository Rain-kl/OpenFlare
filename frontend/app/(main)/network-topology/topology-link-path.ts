import {
  Position,
  type GetBezierPathParams,
  type XYPosition,
} from '@xyflow/react';
import type { TopologyLink } from '@/lib/services/openflare';

// Face across columns for peers, or connect the lower/upper faces across rows.
export function linkPorts(
  source: XYPosition,
  target: XYPosition,
  vertical = false,
) {
  const dx = target.x - source.x;
  const dy = target.y - source.y;
  if (!vertical && Math.abs(dx) >= 190 && Math.abs(dx) > Math.abs(dy) * 1.25) {
    return dx > 0
      ? ([Position.Right, Position.Left] as const)
      : ([Position.Left, Position.Right] as const);
  }
  return dy >= 0
    ? ([Position.Bottom, Position.Top] as const)
    : ([Position.Top, Position.Bottom] as const);
}

export function linkAnchor(box: Box, port: Position) {
  return {
    x:
      box.x +
      box.width *
        (port === Position.Left ? 0 : port === Position.Right ? 1 : 0.5),
    y:
      box.y +
      box.height *
        (port === Position.Top ? 0 : port === Position.Bottom ? 1 : 0.5),
  };
}

// A pair can carry a heartbeat, a mesh link or multiple observations at once.
// Keep each edge selectable and put its real RTT on its own curve.
export function parallelLanes(links: TopologyLink[]) {
  const pairs = new Map<string, string[]>();
  for (const link of links) {
    const key = JSON.stringify([link.source, link.target].sort());
    const ids = pairs.get(key);
    if (ids) ids.push(link.id);
    else pairs.set(key, [link.id]);
  }
  const lanes = new Map<string, number>();
  for (const ids of pairs.values())
    ids.sort().forEach((id, i) => lanes.set(id, i - (ids.length - 1) / 2));
  return lanes;
}

export function topologyCurve(
  params: GetBezierPathParams,
  lane: number,
  along = 0.5,
) {
  const {
    sourceX: sx,
    sourceY: sy,
    targetX: tx,
    targetY: ty,
    sourcePosition,
    targetPosition,
  } = params;
  const vertical =
    sourcePosition === Position.Top || sourcePosition === Position.Bottom;
  const length = Math.abs(vertical ? ty - sy : tx - sx);
  const reach = Math.max(20, Math.min(140, length * 0.42));
  const bend = lane * 50;
  const control = (x: number, y: number, port: Position | undefined) => {
    if (port === Position.Top || port === Position.Bottom) {
      return { x: x + bend, y: y + (port === Position.Top ? -reach : reach) };
    }
    return { x: x + (port === Position.Left ? -reach : reach), y: y + bend };
  };
  const c1 = control(sx, sy, sourcePosition);
  const c2 = control(tx, ty, targetPosition);
  const back = 1 - along;
  const point = (start: number, first: number, second: number, end: number) =>
    back ** 3 * start +
    3 * back ** 2 * along * first +
    3 * back * along ** 2 * second +
    along ** 3 * end;
  return [
    `M${sx},${sy} C${c1.x},${c1.y} ${c2.x},${c2.y} ${tx},${ty}`,
    point(sx, c1.x, c2.x, tx),
    point(sy, c1.y, c2.y, ty),
  ] as const;
}

// Prefer the center; use closer samples near dense crossings before giving up.
const labelSamples = [
  0.5,
  ...Array.from({ length: 11 }, (_, i) => {
    const offset = (i + 1) * 0.04;
    return [0.5 - offset, 0.5 + offset];
  }).flat(),
];

type Box = XYPosition & { width: number; height: number };

export function topologyLabelAnchors(
  labels: {
    id: string;
    curve: GetBezierPathParams;
    lane: number;
    text: string;
  }[],
  nodeBoxes: Box[],
) {
  const anchors = new Map<string, number>();
  const occupied = [...nodeBoxes];
  for (const { id, curve, lane, text } of labels) {
    // Same graph units as the SVG's 11px RTT font, with room for its background.
    const width = text.length * 7 + 16;
    const height = 24;
    for (const along of labelSamples) {
      const [, x, y] = topologyCurve(curve, lane, along);
      const left = x - width / 2;
      const top = y - height / 2;
      if (
        occupied.some(
          (box) =>
            left < box.x + box.width &&
            left + width > box.x &&
            top < box.y + box.height &&
            top + height > box.y,
        )
      )
        continue;
      occupied.push({ x: left, y: top, width, height });
      anchors.set(id, along);
      break;
    }
  }
  return anchors;
}
