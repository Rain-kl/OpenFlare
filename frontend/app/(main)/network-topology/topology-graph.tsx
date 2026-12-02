'use client';

import '@xyflow/react/dist/style.css';

import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import { Maximize, RotateCcw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import {
  Background,
  BaseEdge,
  ControlButton,
  Controls,
  getNodesBounds,
  getViewportForBounds,
  Handle,
  Position,
  ReactFlow,
  useReactFlow,
  useStore,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeProps,
  type OnNodesChange,
  type XYPosition,
} from '@xyflow/react';
import { useTheme } from 'next-themes';

import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  accessToneClass,
  nodeIcons,
  topologyLinkNodes,
  topologyPath,
  topologyProtocol,
  topologyRtt,
  TopologyStatus,
} from './topology-display';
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
        <TopologyStatus status={item.status} />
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
const minZoom = 0.16;

function TopologyControls({
  nodes,
  scopeKey,
  resetVersion,
  onReset,
}: {
  nodes: GraphNode[];
  scopeKey: string;
  resetVersion: number;
  onReset: () => void;
}) {
  const t = useTranslations('networkTopology');
  const { setViewport, viewportInitialized } = useReactFlow();
  const width = useStore((state) => state.width);
  const height = useStore((state) => state.height);
  const fit = () => {
    const bounds = getNodesBounds(nodes);
    void setViewport(
      getViewportForBounds(bounds, width, height, minZoom, 1, 0.13),
    );
  };
  const fitOnResize = useEffectEvent(fit);
  useEffect(() => {
    if (viewportInitialized && width && height) fitOnResize();
  }, [viewportInitialized, width, height, scopeKey, resetVersion]);

  return (
    <Controls
      position='bottom-right'
      showInteractive={false}
      showFitView={false}
    >
      <ControlButton
        aria-label={t('fitView')}
        title={t('fitView')}
        onClick={fit}
      >
        <Maximize aria-hidden='true' style={{ fill: 'none' }} />
      </ControlButton>
      <ControlButton
        aria-label={t('resetLayout')}
        title={t('resetLayout')}
        onClick={onReset}
      >
        <RotateCcw aria-hidden='true' style={{ fill: 'none' }} />
      </ControlButton>
    </Controls>
  );
}

export function TopologyGraph({
  inventory,
  visibleIds,
  links,
  names,
  selectedId,
  selectedLinkId,
  onClearSelection,
  onSelectNode,
  onSelectLink,
}: {
  inventory: TopologyNode[];
  visibleIds: Set<string>;
  links: TopologyLink[];
  names: ReadonlyMap<string, string>;
  selectedId?: string;
  selectedLinkId?: string;
  onClearSelection: () => void;
  onSelectNode: (id: string) => void;
  onSelectLink: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  const { resolvedTheme } = useTheme();
  const [hoveredLinkId, setHoveredLinkId] = useState<string>();
  const [resetVersion, setResetVersion] = useState(0);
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
  const layoutNodes = useMemo(() => {
    const rows = { controller: 0, edge: 0, connector: 0, compute: 0 };
    const columns = { connector: 0, controller: 1, edge: 1, compute: 2 };
    return inventory.flatMap((item): GraphNode[] => {
      const row = rows[item.kind];
      rows[item.kind] += 1;
      if (!visibleIds.has(item.id)) return [];
      return [
        {
          id: item.id,
          type: 'topologyNode',
          position: layout.positions[item.id] ?? {
            x:
              columns[item.kind] * 330 +
              (item.kind === 'edge' && row % 2 ? 44 : 0),
            y:
              item.kind === 'controller'
                ? 0
                : 128 + row * 108 + (item.kind === 'edge' ? 24 : 0),
          },
          width: nodeWidth,
          height: item.access ? 88 : 68,
          data: { item },
          ariaLabel: `${item.name} · ${t(`kind.${item.kind}`)}`,
        },
      ];
    });
  }, [inventory, layout.positions, t, visibleIds]);
  const routes = useMemo(() => {
    const boxes = new Map(
      layoutNodes.map(({ id, position, height }) => [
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
    return links.flatMap((link) => {
      const source = boxes.get(link.source);
      const target = boxes.get(link.target);
      if (!source || !target) return [];
      const points = routeTopologyLink(source, target, obstacles);
      return points.length ? [{ link, points }] : [];
    });
  }, [layoutNodes, links]);

  const relatedLinks = new Set<string>();
  const relatedNodes = new Set(
    selectedId && visibleIds.has(selectedId) ? [selectedId] : [],
  );
  for (const link of links) {
    const pathNodes = topologyLinkNodes(link);
    if (
      link.id === selectedLinkId ||
      (selectedId && pathNodes.includes(selectedId))
    ) {
      relatedLinks.add(link.id);
      pathNodes.forEach((id) => relatedNodes.add(id));
    }
  }
  const focusing = relatedNodes.size > 0;
  const nodes = layoutNodes.map((node) => ({
    ...node,
    selected: node.id === selectedId,
    style: { opacity: focusing && !relatedNodes.has(node.id) ? 0.45 : 1 },
  }));
  const edges = routes.map(({ link, points }): GraphEdge => {
    const selected = link.id === selectedLinkId;
    const focused = relatedLinks.has(link.id);
    const labelVisible = selected || link.id === hoveredLinkId;
    const heartbeat = link.protocol === 'heartbeat';
    const protocol = topologyProtocol(t, link.protocol);
    const state = t(`status.${link.status}`);
    const label =
      link.rtt_ms == null
        ? [protocol, state].filter(Boolean).join(' · ')
        : `${protocol} · ${topologyRtt(t, link.rtt_ms)}`;
    const stroke = heartbeat
      ? 'var(--color-muted-foreground)'
      : {
          connected: 'var(--color-success)',
          failed: 'var(--color-destructive)',
          candidate: 'var(--color-warning)',
          stale: 'var(--color-warning)',
        }[link.status];
    return {
      id: link.id,
      source: link.source,
      target: link.target,
      type: 'topologyLink',
      data: { points },
      selected,
      zIndex: labelVisible ? 2 : focused ? 1 : 0,
      ariaLabel: `${topologyPath(link, names)} · ${label}`,
      style: {
        stroke,
        strokeWidth: focused || labelVisible ? 2.8 : heartbeat ? 1 : 1.7,
        opacity:
          focusing && !focused && !labelVisible
            ? 0.23
            : heartbeat && !focused && !labelVisible
              ? 0.55
              : 1,
        strokeDasharray:
          link.status === 'connected'
            ? undefined
            : link.status === 'failed'
              ? '6 4'
              : '2 4',
      },
      label: labelVisible ? label : undefined,
      labelStyle: { fill: 'var(--foreground)', fontSize: 11 },
      labelBgStyle: { fill: 'var(--card)', fillOpacity: 1 },
      labelBgPadding: [5, 3],
      labelBgBorderRadius: 4,
    };
  });

  return (
    <div
      className='h-[clamp(22rem,calc(100svh-20rem),58rem)] w-full overflow-hidden bg-muted/20'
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
        minZoom={minZoom}
        maxZoom={1.6}
        nodesDraggable
        selectNodesOnDrag={false}
        nodeDragThreshold={4}
        nodesConnectable={false}
        connectOnClick={false}
        zoomOnDoubleClick={false}
        zoomOnScroll={false}
        preventScrolling={false}
        deleteKeyCode={null}
        onNodesChange={onNodesChange}
        onPaneClick={onClearSelection}
        onEdgeMouseEnter={(_, edge) => setHoveredLinkId(edge.id)}
        onEdgeMouseLeave={() => setHoveredLinkId(undefined)}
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
        }}
      >
        <Background gap={22} color='var(--color-border)' />
        <TopologyControls
          nodes={layoutNodes}
          scopeKey={JSON.stringify(layoutNodes.map(({ id }) => id))}
          resetVersion={resetVersion}
          onReset={() => {
            setLayout({ positions: {}, dragging: false });
            setResetVersion((version) => version + 1);
          }}
        />
      </ReactFlow>
    </div>
  );
}
