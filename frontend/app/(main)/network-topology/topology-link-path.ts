import {
  Position,
  type GetBezierPathParams,
  type XYPosition,
} from '@xyflow/react';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';

// Face across columns for peers, or connect the lower/upper faces across rows.
export function linkPorts(
  source: XYPosition,
  target: XYPosition,
  vertical = false,
) {
  const dx = target.x - source.x;
  const dy = target.y - source.y;
  if (!vertical && Math.abs(dx) > Math.abs(dy) * 1.25) {
    return dx > 0
      ? ([Position.Right, Position.Left] as const)
      : ([Position.Left, Position.Right] as const);
  }
  return dy >= 0
    ? ([Position.Bottom, Position.Top] as const)
    : ([Position.Top, Position.Bottom] as const);
}

const width = 156;
export const desktopSize = { width, height: 144, radius: 48 };
export const mobileSize = { width, height: 106, radius: 30 };
type Device = { position: XYPosition; data: { item: TopologyNode } };
export function linkGeometry(a: Device, b: Device, mobile: boolean) {
  const { height, radius } = mobile ? mobileSize : desktopSize;
  const controller = a.data.item.kind === 'controller';
  const peer = a.data.item.kind === 'edge' && b.data.item.kind === 'edge';
  const [from, to] = linkPorts(
    a.position,
    b.position,
    (mobile ? peer : !peer) && Math.abs(b.position.y - a.position.y) > height,
  );
  const side = Math.sign(b.position.x - a.position.x);
  const fan =
    controller &&
    b.position.y > a.position.y &&
    Math.abs(b.position.x - a.position.x) > 100;
  const start = fan ? (side > 0 ? Position.Right : Position.Left) : from;
  const end = fan && mobile ? start : to;
  const source = anchor(a.position, start, height, radius),
    target = anchor(b.position, end, height, radius);

  return {
    start,
    end,
    curve: {
      sourcePosition: start,
      targetPosition: end,
      sourceX: source.x,
      sourceY: source.y,
      targetX: target.x,
      targetY: target.y,
    },
  };
}
function anchor(
  { x, y }: XYPosition,
  side: Position,
  height: number,
  radius: number,
) {
  if (side === Position.Left || side === Position.Right)
    return {
      x: x + width / 2 + (side === Position.Left ? -radius : radius),
      y: y + radius,
    };
  return { x: x + width / 2, y: side === Position.Top ? y : y + height };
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
  const arch =
    !vertical && Math.abs(ty - sy) < 100 && length > 300
      ? -Math.min(156, length * 0.25)
      : 0;
  const bend = lane * 50 + arch;
  const control = (x: number, y: number, port: Position | undefined) => {
    if (port === Position.Top || port === Position.Bottom) {
      return { x: x + bend, y: y + (port === Position.Top ? -reach : reach) };
    }
    return { x: x + (port === Position.Left ? -reach : reach), y: y + bend };
  };
  const c1 = control(sx, sy, sourcePosition);
  const c2 = control(tx, ty, targetPosition);
  // Fold same-side heartbeat paths around the outside of the mobile column.
  if (!vertical && sourcePosition === targetPosition) {
    const sign = sourcePosition === Position.Left ? -1 : 1;
    const side =
      (sign < 0 ? Math.min(sx, tx) : Math.max(sx, tx)) +
      sign * (76 + Math.min(64, Math.abs(ty - sy) * 0.1));
    c1.x = c2.x = side;
  }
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
    const width = Array.from(text).reduce(
      (w, c) => w + (c.charCodeAt(0) > 255 ? 13 : 7.5),
      18,
    );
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
