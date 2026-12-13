import { Position } from '@xyflow/react';
import { describe, expect, it } from 'vitest';
import {
  linkPorts,
  parallelLanes,
  topologyCurve,
} from '@/app/(main)/network-topology/topology-link-path';
import type { TopologyLink } from '@/lib/services/openflare';
const observed = (
  id: string,
  source: string,
  target: string,
): TopologyLink => ({
  id,
  source,
  target,
  protocol: 'mesh',
  status: 'connected',
});
describe('topology link geometry', () => {
  it('chooses facing ports across columns and the outer side between peers', () => {
    const a = { x: 0, y: 20 },
      b = { x: 400, y: 60 };
    expect(linkPorts(a, b)).toEqual([Position.Right, Position.Left]);
    expect(linkPorts(b, a)).toEqual([Position.Left, Position.Right]);
    expect(linkPorts(a, { x: 80, y: 140 })).toEqual([
      Position.Right,
      Position.Right,
    ]);
  });
  it('assigns stable lanes for opposite observations without inventing links', () => {
    const links = [
      observed('m', 'a', 'b'),
      observed('h', 'b', 'a'),
      observed('o', 'c', 'a'),
    ];
    const first = parallelLanes(links);
    expect(first).toEqual(parallelLanes([...links].reverse()));
    expect(first.size).toBe(3);
    expect(first.get('h')).toBe(-0.5);
    expect(first.get('m')).toBe(0.5);
    expect(first.get('o')).toBe(0);
  });
  it('puts parallel RTT labels on different curves and peer labels outside their cards', () => {
    const right = Position.Right,
      left = Position.Left;
    const p = {
      sourceX: 0,
      sourceY: 10,
      sourcePosition: right,
      targetX: 280,
      targetY: 70,
      targetPosition: left,
    };
    const a = topologyCurve(p, -0.5),
      b = topologyCurve(p, 0.5);
    expect(a[0]).not.toBe(b[0]);
    expect(a[2]).toBeLessThan(b[2]);
    const same = topologyCurve({ ...p, targetX: 80, targetPosition: right }, 0);
    expect(same[1]).toBeGreaterThan(80);
    expect(same[2]).toBe(40);
    const peer = { ...p, targetX: 80, targetPosition: right };
    expect(
      topologyCurve(peer, 0.5)[1] - topologyCurve(peer, -0.5)[1],
    ).toBeGreaterThan(55);
    expect(topologyCurve(p, 0)[0]).toContain('C');
  });
});
