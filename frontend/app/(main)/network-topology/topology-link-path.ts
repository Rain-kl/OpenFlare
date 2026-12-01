import { Position, type XYPosition } from '@xyflow/react';

export interface NodeBox {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const clearance = 16;

const portSides = [
  Position.Left,
  Position.Right,
  Position.Top,
  Position.Bottom,
] as const;

function port(box: NodeBox, side: Position) {
  const x = (box.left + box.right) / 2;
  const y = (box.top + box.bottom) / 2;
  switch (side) {
    case Position.Left:
      return [
        { x: box.left, y },
        { x: box.left - clearance, y },
      ];
    case Position.Right:
      return [
        { x: box.right, y },
        { x: box.right + clearance, y },
      ];
    case Position.Top:
      return [
        { x, y: box.top },
        { x, y: box.top - clearance },
      ];
    case Position.Bottom:
      return [
        { x, y: box.bottom },
        { x, y: box.bottom + clearance },
      ];
  }
}

function distance(a: XYPosition, b: XYPosition) {
  return Math.abs(a.x - b.x) + Math.abs(a.y - b.y);
}

function blocked(a: XYPosition, b: XYPosition, boxes: NodeBox[]) {
  return boxes.some((box) =>
    a.y === b.y
      ? a.y > box.top &&
        a.y < box.bottom &&
        Math.min(a.x, b.x) < box.right &&
        Math.max(a.x, b.x) > box.left
      : a.x > box.left &&
        a.x < box.right &&
        Math.min(a.y, b.y) < box.bottom &&
        Math.max(a.y, b.y) > box.top,
  );
}

function clearPath(points: XYPosition[], boxes: NodeBox[]) {
  return points.every(
    (point, i) => i === 0 || !blocked(points[i - 1], point, boxes),
  );
}

function gridPath(start: XYPosition, end: XYPosition, boxes: NodeBox[]) {
  const axis = (a: number, b: number, values: number[]) =>
    [...new Set([a, b, ...values])].sort((x, y) => x - y);
  const xs = axis(
    start.x,
    end.x,
    boxes.flatMap(({ left, right }) => [left, right]),
  );
  const ys = axis(
    start.y,
    end.y,
    boxes.flatMap(({ top, bottom }) => [top, bottom]),
  );
  const id = (x: number, y: number) => y * xs.length + x;
  const first = id(xs.indexOf(start.x), ys.indexOf(start.y));
  const last = id(xs.indexOf(end.x), ys.indexOf(end.y));
  const point = (index: number) => ({
    x: xs[index % xs.length],
    y: ys[Math.floor(index / xs.length)],
  });
  const queue = [first];
  const parents = new Map([[first, -1]]);
  for (let cursor = 0; cursor < queue.length; cursor++) {
    const current = queue[cursor];
    if (current === last) {
      const path: XYPosition[] = [];
      for (let step = last; step >= 0; step = parents.get(step) ?? -1) {
        path.push(point(step));
      }
      return path.reverse();
    }
    const x = current % xs.length;
    const y = Math.floor(current / xs.length);
    const candidates = [
      ...(x > 0 ? [current - 1] : []),
      ...(x < xs.length - 1 ? [current + 1] : []),
      ...(y > 0 ? [current - xs.length] : []),
      ...(y < ys.length - 1 ? [current + xs.length] : []),
    ];
    for (const next of candidates) {
      if (parents.has(next) || blocked(point(current), point(next), boxes))
        continue;
      parents.set(next, current);
      queue.push(next);
    }
  }
}

export function routeTopologyLink(
  source: NodeBox,
  target: NodeBox,
  nodes: NodeBox[],
) {
  const pairings = portSides
    .flatMap((sourceSide) =>
      portSides.map((targetSide) => {
        const [from, exit] = port(source, sourceSide);
        const [to, enter] = port(target, targetSide);
        return {
          from,
          exit,
          to,
          enter,
          cost: distance(from, to) + distance(exit, enter),
        };
      }),
    )
    .sort((a, b) => a.cost - b.cost);
  const boxes = nodes.map(({ left, top, right, bottom }) => ({
    left: left - clearance,
    top: top - clearance,
    right: right + clearance,
    bottom: bottom + clearance,
  }));
  const obstacles = nodes.filter((box) => box !== source && box !== target);
  const exits = pairings.filter(
    ({ from, exit, to, enter }) =>
      !blocked(from, exit, obstacles) && !blocked(to, enter, obstacles),
  );

  for (const { from, exit, to, enter } of exits) {
    const paths = [
      [exit, { x: enter.x, y: exit.y }, enter],
      [exit, { x: exit.x, y: enter.y }, enter],
    ];
    const middle = paths.find((points) => clearPath(points, boxes));
    if (middle) return simplify([from, ...middle, to]);
  }
  for (const { from, exit, to, enter } of exits) {
    const middle = gridPath(exit, enter, boxes);
    if (middle) return simplify([from, ...middle, to]);
  }
  // A card can be dragged completely over either endpoint.
  return [];
}

function simplify(points: XYPosition[]) {
  const corners: XYPosition[] = [];
  for (const point of points) {
    const last = corners.at(-1);
    const before = corners.at(-2);
    if (last && point.x === last.x && point.y === last.y) continue;
    if (
      last &&
      before &&
      ((last.x === point.x && last.x === before.x) ||
        (last.y === point.y && last.y === before.y))
    ) {
      corners[corners.length - 1] = point;
    } else {
      corners.push(point);
    }
  }
  return corners;
}

export function topologyLinkLabel(points: XYPosition[]) {
  let longest = 0;
  let label = points[0];
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1];
    const b = points[i];
    const length = distance(a, b);
    if (length > longest) {
      longest = length;
      label = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
    }
  }
  return label;
}
