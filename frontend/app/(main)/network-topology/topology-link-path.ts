import {
  getBezierPath,
  Position,
  type GetBezierPathParams,
  type XYPosition,
} from '@xyflow/react';
import type { TopologyLink } from '@/lib/services/openflare';

// Keep edges between peers in the same column outside their cards.
export function linkPorts(source: XYPosition, target: XYPosition) {
  if (Math.abs(source.x - target.x) < 170)
    return [Position.Right, Position.Right] as const;
  return source.x < target.x
    ? ([Position.Right, Position.Left] as const)
    : ([Position.Left, Position.Right] as const);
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

export function topologyCurve(params: GetBezierPathParams, lane: number) {
  const {
    sourceX: sx,
    sourceY: sy,
    targetX: tx,
    targetY: ty,
    sourcePosition,
    targetPosition,
  } = params;
  if (!lane && sourcePosition !== targetPosition) return getBezierPath(params);
  const reach = Math.max(
    sourcePosition === targetPosition ? 150 : 60,
    Math.min(180, Math.abs(tx - sx) * 0.38 + Math.abs(ty - sy) * 0.25),
  );
  const side = (port: Position | undefined) =>
    port === Position.Left ? -1 : 1;
  const same = sourcePosition === targetPosition;
  const dx = same ? lane * 84 : 0,
    dy = same ? 0 : lane * 36;
  const c1 = { x: sx + side(sourcePosition) * reach + dx, y: sy + dy };
  const c2 = { x: tx + side(targetPosition) * reach + dx, y: ty + dy };
  return [
    `M${sx},${sy} C${c1.x},${c1.y} ${c2.x},${c2.y} ${tx},${ty}`,
    (sx + 3 * c1.x + 3 * c2.x + tx) / 8,
    (sy + 3 * c1.y + 3 * c2.y + ty) / 8,
  ] as const;
}
