'use client';

import '@xyflow/react/dist/style.css';

import { useEffect, useMemo, useState } from 'react';
import { useTranslations } from 'next-intl';
import {
  Background,
  BaseEdge,
  Controls,
  Handle,
  Position,
  ReactFlow,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeProps,
  type OnNodesChange,
  type XYPosition,
} from '@xyflow/react';
import { useTheme } from 'next-themes';

import { StatusBadge } from '@/components/common';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import { accessToneClass, nodeIcons, statusTone } from './topology-display';
import {
  type NodeBox,
  routeTopologyLink,
  topologyLinkLabel,
} from './topology-link-path';

type GraphNode = Node<{ item: TopologyNode }, 'topologyNode'>;
type GraphEdge = Edge<{ points: XYPosition[] }, 'topologyLink'>;
type Positions = Record<string, XYPosition>;
const positionKey = 'openflare:network-topology:positions';
const nodeWidth = 192;

function loadPositions(): Positions {
  try {
    const values: unknown = JSON.parse(
      localStorage.getItem(positionKey) ?? '{}',
    );
    if (!values || typeof values !== 'object') return {};
    return Object.fromEntries(
      Object.entries(values).filter(
        ([, value]) => Number.isFinite(value?.x) && Number.isFinite(value?.y),
      ),
    );
  } catch {
    return {};
  }
}

function TopologyGraphEdge({
  id,
  data,
  style,
  label,
  labelStyle,
  labelBgStyle,
  labelBgPadding,
  labelBgBorderRadius,
}: EdgeProps<GraphEdge>) {
  const points = data?.points;
  if (!points?.length) return null;
  const path = points
    .map(({ x, y }, i) => `${i === 0 ? 'M' : 'L'} ${x} ${y}`)
    .join(' ');
  const { x, y } = topologyLinkLabel(points);
  return (
    <BaseEdge
      id={id}
      path={path}
      style={style}
      label={label}
      labelX={x}
      labelY={y}
      labelStyle={labelStyle}
      labelBgStyle={labelBgStyle}
      labelBgPadding={labelBgPadding}
      labelBgBorderRadius={labelBgBorderRadius}
    />
  );
}

function TopologyGraphNode({ data, selected }: NodeProps<GraphNode>) {
  const t = useTranslations('networkTopology');
  const item = data.item;
  const Icon = nodeIcons[item.kind];
  return (
    <div
      className={cn(
        'h-full w-full rounded-lg border border-dashed bg-card px-3 py-2 text-card-foreground transition-colors',
        selected && 'border-primary bg-accent',
      )}
    >
      <Handle type='target' position={Position.Left} className='invisible' />
      <div className='flex min-w-0 items-center gap-2'>
        <Icon className='size-4 shrink-0 text-primary' aria-hidden='true' />
        <span className='truncate text-sm font-medium' title={item.name}>
          {item.name}
        </span>
      </div>
      <div className='mt-1.5 flex items-center justify-between gap-1.5'>
        <span className='truncate text-xs text-muted-foreground'>
          {t(`kind.${item.kind}`)}
        </span>
        <StatusBadge tone={statusTone(item.status)}>
          {t.has(`status.${item.status}`)
            ? t(`status.${item.status}`)
            : item.status}
        </StatusBadge>
      </div>
      {item.access && (
        <p
          className={cn(
            'mt-1.5 truncate text-xs',
            accessToneClass(item.access),
          )}
          title={
            t.has(`access.${item.access}`)
              ? t(`access.${item.access}`)
              : item.access
          }
        >
          {t.has(`access.${item.access}`)
            ? t(`access.${item.access}`)
            : item.access}
        </p>
      )}
      <Handle type='source' position={Position.Right} className='invisible' />
    </div>
  );
}

const nodeTypes = { topologyNode: TopologyGraphNode };
const edgeTypes = { topologyLink: TopologyGraphEdge };
const fitViewOptions = { maxZoom: 1, padding: 0.2 };

export function TopologyGraph({
  inventory,
  links,
  selectedId,
  selectedLinkId,
  onClearSelection,
  onSelectNode,
  onSelectLink,
}: {
  inventory: TopologyNode[];
  links: TopologyLink[];
  selectedId?: string;
  selectedLinkId?: string;
  onClearSelection: () => void;
  onSelectNode: (id: string) => void;
  onSelectLink: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  const { resolvedTheme } = useTheme();
  const [layout, setLayout] = useState(() => ({
    positions: loadPositions(),
    dragging: false,
  }));
  useEffect(() => {
    if (layout.dragging) return;
    try {
      localStorage.setItem(positionKey, JSON.stringify(layout.positions));
    } catch {
      // The layout remains usable when browser storage is unavailable.
    }
  }, [layout]);
  const onNodesChange: OnNodesChange<GraphNode> = (changes) => {
    const selected = changes.find(
      (change) => change.type === 'select' && change.selected,
    );
    if (selected?.type === 'select' && selected.id !== selectedId)
      onSelectNode(selected.id);
    const moves = changes.filter((change) => change.type === 'position');
    if (!moves.length) return;
    setLayout(({ positions }) => {
      const next = { ...positions };
      for (const move of moves) {
        if (move.position) next[move.id] = move.position;
      }
      return { positions: next, dragging: moves.some((move) => move.dragging) };
    });
  };
  const linked = useMemo(() => {
    const neighbors = new Set<string>();
    for (const link of links) {
      if (link.source === selectedId) neighbors.add(link.target);
      if (link.target === selectedId) neighbors.add(link.source);
    }
    return neighbors;
  }, [links, selectedId]);
  const nodes = useMemo(() => {
    const rows = { controller: 0, edge: 0, relay: 0, connector: 0, compute: 0 };
    const columns = {
      controller: 1,
      edge: 0,
      relay: 1,
      connector: 2,
      compute: 2,
    };
    const connectorCount = inventory.filter(
      (item) => item.kind === 'connector',
    ).length;
    return inventory.map((item): GraphNode => {
      const row = rows[item.kind]++;
      const offset = item.kind === 'compute' ? connectorCount : 0;
      return {
        id: item.id,
        type: 'topologyNode',
        position: layout.positions[item.id] ?? {
          x: columns[item.kind] * 264,
          y: item.kind === 'controller' ? 0 : 136 + (row + offset) * 116,
        },
        width: nodeWidth,
        height: item.access ? 88 : 68,
        data: { item },
        selected: item.id === selectedId,
        ariaLabel: `${item.name} · ${t(`kind.${item.kind}`)}`,
        style: {
          opacity:
            selectedId && selectedId !== item.id && !linked.has(item.id)
              ? 0.48
              : 1,
        },
      };
    });
  }, [inventory, layout.positions, linked, selectedId, t]);
  const edges = useMemo(() => {
    const names = new Map(inventory.map((item) => [item.id, item.name]));
    const boxes = new Map(
      nodes.map(({ id, position, height }) => [
        id,
        {
          left: position.x,
          top: position.y,
          right: position.x + nodeWidth,
          bottom: position.y + (height ?? 68),
        } satisfies NodeBox,
      ]),
    );
    const obstacles = [...boxes.values()];
    return links.flatMap((link): GraphEdge[] => {
      const source = boxes.get(link.source);
      const target = boxes.get(link.target);
      if (!source || !target) return [];
      const points = routeTopologyLink(source, target, obstacles);
      if (!points.length) return [];
      const selected = link.id === selectedLinkId;
      const focused =
        selected || link.source === selectedId || link.target === selectedId;
      const heartbeat = link.protocol === 'heartbeat';
      const color =
        link.status === 'connected' && !heartbeat
          ? 'var(--color-success)'
          : link.status === 'failed'
            ? 'var(--color-destructive)'
            : 'var(--color-muted-foreground)';
      const label = heartbeat
        ? t('heartbeat')
        : link.rtt_ms != null
          ? `${link.protocol.toUpperCase()} · ${t('milliseconds', { value: Number(link.rtt_ms.toFixed(1)) })}`
          : link.status === 'failed' &&
              link.diagnostic_code &&
              t.has(`diagnostic.${link.diagnostic_code}`)
            ? t(`diagnostic.${link.diagnostic_code}`)
            : t(`status.${link.status}`);
      return [
        {
          id: link.id,
          source: link.source,
          target: link.target,
          type: 'topologyLink',
          data: { points },
          selected,
          ariaLabel: `${names.get(link.source)} → ${names.get(link.target)} · ${link.protocol.toUpperCase()} · ${label}`,
          style: {
            stroke: color,
            strokeWidth: focused ? 2.4 : heartbeat ? 1 : 1.4,
            opacity:
              selectedId && !focused ? 0.24 : heartbeat && !focused ? 0.45 : 1,
            strokeDasharray: link.status === 'connected' ? undefined : '5 4',
          },
          label:
            focused || (!heartbeat && !selectedId && inventory.length <= 30)
              ? label
              : undefined,
          labelStyle: { fill: 'var(--foreground)', fontSize: 11 },
          labelBgStyle: { fill: 'var(--card)', fillOpacity: 1 },
          labelBgPadding: [5, 3],
          labelBgBorderRadius: 4,
        },
      ];
    });
  }, [inventory, links, nodes, selectedId, selectedLinkId, t]);

  return (
    <div
      className='h-[min(63vh,720px)] min-h-80 w-full overflow-hidden rounded-lg border border-dashed bg-muted/20'
      onKeyDown={(event) => {
        if (event.key === 'Escape') onClearSelection();
      }}
    >
      <ReactFlow
        aria-label={t('graph')}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        nodes={nodes}
        edges={edges}
        colorMode={resolvedTheme === 'dark' ? 'dark' : 'light'}
        fitView
        fitViewOptions={fitViewOptions}
        minZoom={0.16}
        maxZoom={1.6}
        nodesDraggable
        selectNodesOnDrag={false}
        nodeDragThreshold={4}
        nodesConnectable={false}
        connectOnClick={false}
        zoomOnDoubleClick={false}
        zoomOnScroll={false}
        deleteKeyCode={null}
        onNodesChange={onNodesChange}
        onPaneClick={onClearSelection}
        onEdgesChange={(changes) => {
          const selected = changes.find(
            (change) => change.type === 'select' && change.selected,
          );
          if (selected?.type === 'select' && selected.id !== selectedLinkId)
            onSelectLink(selected.id);
        }}
        ariaLabelConfig={{
          'controls.ariaLabel': t('graph'),
          'controls.zoomIn.ariaLabel': t('zoomIn'),
          'controls.zoomOut.ariaLabel': t('zoomOut'),
          'controls.fitView.ariaLabel': t('fitView'),
        }}
      >
        <Background gap={22} color='var(--color-border)' />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}
