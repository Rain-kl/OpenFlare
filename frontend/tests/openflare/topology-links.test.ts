import { Position } from '@xyflow/react';
import { describe, expect, it } from 'vitest';
import {
  linkPorts,
  parallelLanes,
  topologyCurve,
  topologyLabelAnchors,
} from '@/app/(main)/network-topology/topology-link-path';
import { topologyLayout } from '@/app/(main)/network-topology/topology-layout';
import type { TopologyNode, TopologyLink } from '@/lib/services/openflare';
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
  it('chooses facing ports across columns and the vertical ports between stacked nodes', () => {
    const a = { x: 0, y: 20 },
      b = { x: 400, y: 60 };
    expect(linkPorts(a, b)).toEqual([Position.Right, Position.Left]);
    expect(linkPorts(b, a)).toEqual([Position.Left, Position.Right]);
    expect(linkPorts(a, { x: 80, y: 140 })).toEqual([
      Position.Bottom,
      Position.Top,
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
    const vertical = {
      ...p,
      targetX: 0,
      sourcePosition: Position.Bottom,
      targetPosition: Position.Top,
    };
    const leftLane = topologyCurve(vertical, -0.5);
    const rightLane = topologyCurve(vertical, 0.5);
    expect(leftLane[1]).toBeLessThan(rightLane[1]);
    expect(leftLane[2]).toBe(40);
    expect(topologyCurve(p, 0)[0]).toContain('C');
  });
  it('spreads RTT labels along their curves without covering a card', () => {
    const curve = {
      sourceX: 0,
      sourceY: 30,
      sourcePosition: Position.Right,
      targetX: 280,
      targetY: 30,
      targetPosition: Position.Left,
    };
    const labels = [
      { id: 'one', text: '0 ms', curve, lane: 0 },
      { id: 'two', text: '125 ms', curve, lane: 0 },
    ];
    const anchors = topologyLabelAnchors(labels, [
      { x: 115, y: 0, width: 50, height: 68 },
    ]);
    const first = anchors.get('one');
    const second = anchors.get('two');
    expect(first).toBeDefined();
    expect(second).toBeDefined();
    const [, firstX] = topologyCurve(curve, 0, first);
    const [, secondX] = topologyCurve(curve, 0, second);
    expect(Math.abs(firstX - secondX)).toBeGreaterThan(51);
    expect(Math.abs(firstX - 140)).toBeGreaterThan(47);
    expect(Math.abs(secondX - 140)).toBeGreaterThan(54);
  });
});

describe('topology tag groups', () => {
  it('places every physical node once from its real assigned labels, not its reported region', () => {
    const apac = { tag_id: 7, kind: 'region', name: 'Asia Pacific' } as const;
    const service = { tag_id: 2, kind: 'ordinary', name: 'Premium' } as const;
    const nodes: TopologyNode[] = [
      {
        id: 'controller',
        ref_id: 0,
        kind: 'controller',
        name: 'Controller',
        status: 'online',
      },
      {
        id: 'edge:a',
        ref_id: 1,
        kind: 'edge',
        name: 'Tokyo',
        status: 'online',
        region: 'US',
        tags: [service, apac],
      },
      {
        id: 'edge:b',
        ref_id: 2,
        kind: 'edge',
        name: 'Osaka',
        status: 'online',
        tags: [apac],
      },
      {
        id: 'edge:c',
        ref_id: 3,
        kind: 'edge',
        name: 'Untagged',
        status: 'online',
        region: 'Tokyo',
      },
      {
        id: 'edge:d',
        ref_id: 4,
        kind: 'edge',
        name: 'Seattle',
        status: 'offline',
        tags: [service],
      },
      {
        id: 'compute:1',
        ref_id: 5,
        kind: 'compute',
        name: 'Compute',
        status: 'online',
        tags: [apac],
      },
    ];
    const { positions, bounds } = topologyLayout(nodes, {
      untagged: 'Untagged',
      endpoints: 'Compute and tunnels',
    });
    expect(positions.size).toBe(nodes.length);
    const inside = (id: string, group: string) => {
      const pos = positions.get(id)!;
      const rect = bounds.find(({ id }) => id === group)!;
      return (
        pos.x >= rect.x &&
        pos.y >= rect.y &&
        pos.x + pos.width <= rect.x + rect.width &&
        pos.y + pos.height <= rect.y + rect.height
      );
    };
    expect(inside('edge:a', 'tag:7')).toBe(true);
    expect(inside('edge:b', 'tag:7')).toBe(true);
    expect(inside('edge:c', 'tag:0')).toBe(true);
    expect(inside('edge:d', 'tag:2')).toBe(true);
    expect(inside('compute:1', 'endpoints')).toBe(true);
    expect(positions.get('controller')!.y).toBeLessThan(
      positions.get('edge:a')!.y,
    );
  });
});
