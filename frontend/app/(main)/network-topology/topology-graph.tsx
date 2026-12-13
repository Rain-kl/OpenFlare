'use client';

import '@xyflow/react/style.css';

import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import { RotateCcw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import {
  Background,
  BaseEdge,
  ControlButton,
  Controls,
  MiniMap,
  Handle,
  Position,
  ReactFlow,
  useReactFlow,
  useViewportStore,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeProps,
  type OnNodesChange,
  type XYPosition,
} from '@xyflow/react';

import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  accessToneClass,
  nodeIcons,
  topologyLinkNodes,
  topologyPath,
  topologyProtocol,
  topologyRtt,
} from './topology-display';
import { linkPorts, parallelLanes, topologyCurve } from './topology-link-path';
type GraphNode = Node<{ item: TopologyNode }, 'topologyNode'>;
type GraphEdge = Edge<{ lane: number }, 'topologyLink'>;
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

function TopologyGraphEdge(props: EdgeProps<GraphEdge>) {
  const [path, x, y] = topologyCurve(props, props.data?.lane ?? 0);
  return (
    <BaseEdge
      id={props.id}
      path={path}
      style={props.style}
      label={props.label}
      labelX={x}
      labelY={y}
      labelStyle={props.labelStyle}
      labelBgStyle={props.labelBgStyle}
      labelBgPadding={[4, 2]}
      labelBgBorderRadius={4}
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
        item.status === 'offline' && 'grayscale bg-muted text-muted-foreground',
      )}
    >
      {[Position.Left, Position.Right].flatMap((side) =>
        (['source', 'target'] as const).map((type) => (
          <Handle
            key={side + type}
            id={side + '-' + type}
            position={side}
            type={type}
            className='invisible'
          />
        )),
      )}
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
    </div>
  );
}

const nodeTypes = { topologyNode: TopologyGraphNode };
const edgeTypes = { topologyLink: TopologyGraphEdge };
const minZoom = 0.16;

const fitOptions = { padding: 0.14, minZoom, maxZoom: 1 };

function TopologyControls({
  scopeKey,
  resetVersion,
  onReset,
}: {
  scopeKey: string;
  resetVersion: number;
  onReset: () => void;
}) {
  const t = useTranslations('networkTopology');
  const { fitView, viewportInitialized } = useReactFlow();
  const width = useViewportStore((v) => v.width),
    height = useViewportStore((v) => v.height);
  const refit = useEffectEvent(() => {
    void fitView(fitOptions);
  });
  useEffect(() => {
    if (viewportInitialized && width && height) refit();
  }, [viewportInitialized, width, height, scopeKey, resetVersion]);
  return (
    <Controls
      position='bottom-left'
      showInteractive={false}
      fitViewOptions={fitOptions}
    >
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
    const selected = changes
      .getByType('select')
      .find((change) => change.selected);
    if (selected?.type === 'select' && selected.id !== selectedId)
      onSelectNode(selected.id);
    const moves = changes.getByType('position');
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
    const edgeCount = inventory.filter((item) => item.kind === 'edge').length;
    let edgeRow = 0,
      leafRow = 0;
    return inventory.flatMap((item): GraphNode[] => {
      const row =
        item.kind === 'edge'
          ? edgeRow++
          : item.kind === 'controller'
            ? 0
            : leafRow++;
      if (!visibleIds.has(item.id)) return [];
      return [
        {
          id: item.id,
          type: 'topologyNode',
          position: layout.positions[item.id] ?? {
            x:
              item.kind === 'controller'
                ? 0
                : item.kind === 'edge'
                  ? 320 + (row % 2) * 80
                  : 740 + (row % 2) * 68,
            y:
              item.kind === 'controller'
                ? Math.max(0, (edgeCount - 1) * 69 + 10)
                : row * 138 + (item.kind === 'edge' ? 0 : 47),
          },
          width: nodeWidth,
          height: item.access ? 88 : 68,
          data: { item },
          ariaLabel: [
            item.name,
            t(`kind.${item.kind}`),
            item.status === 'offline' ? t('status.offline') : null,
          ]
            .filter(Boolean)
            .join(' · '),
        },
      ];
    });
  }, [inventory, layout.positions, t, visibleIds]);
  const byId = new Map(layoutNodes.map((node) => [node.id, node.position]));
  const lanes = useMemo(() => parallelLanes(links), [links]);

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
  const edges = links.flatMap((link): GraphEdge[] => {
    const source = byId.get(link.source),
      target = byId.get(link.target);
    if (!source || !target) return [];
    const [from, to] = linkPorts(source, target);

    const selected = link.id === selectedLinkId;
    const focused = relatedLinks.has(link.id);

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
    return [
      {
        id: link.id,
        sourceHandle: from + '-source',
        targetHandle: to + '-target',
        source: link.source,
        target: link.target,
        type: 'topologyLink',
        data: { lane: lanes.get(link.id) ?? 0 },
        selected,
        zIndex: selected ? 2 : focused ? 1 : 0,
        ariaLabel: `${topologyPath(link, names)} · ${label}`,
        style: {
          stroke,
          strokeWidth: focused ? 2.8 : heartbeat ? 1 : 1.7,
          opacity:
            focusing && !focused ? 0.23 : heartbeat && !focused ? 0.55 : 1,
          strokeDasharray:
            link.status === 'connected'
              ? undefined
              : link.status === 'failed'
                ? '6 4'
                : '2 4',
        },
        label: link.rtt_ms == null ? undefined : topologyRtt(t, link.rtt_ms),
        labelStyle: { fill: 'var(--foreground)', fontSize: 11 },
        labelBgStyle: { fill: 'var(--card)', fillOpacity: 1 },
        labelBgPadding: [5, 3],
        labelBgBorderRadius: 4,
      },
    ];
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
        fitView
        fitViewOptions={fitOptions}
        attributionPosition='top-right'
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
        onNodeClick={(_, node) => onSelectNode(node.id)}
        onEdgeClick={(_, edge) => onSelectLink(edge.id)}
        onEdgesChange={(changes) => {
          const selected = changes
            .getByType('select')
            .find((change) => change.selected);
          if (selected?.type === 'select' && selected.id !== selectedLinkId)
            onSelectLink(selected.id);
        }}
        ariaLabelConfig={{
          'controls.ariaLabel': t('graph'),
          'controls.fitView.ariaLabel': t('fitView'),
          'controls.zoomIn.ariaLabel': t('zoomIn'),
          'controls.zoomOut.ariaLabel': t('zoomOut'),
        }}
      >
        <Background gap={22} color='var(--color-border)' />
        <MiniMap<GraphNode>
          pannable
          zoomable
          style={{ width: 120, height: 80 }}
          nodeColor={(node) =>
            node.data.item.status === 'offline'
              ? 'var(--muted-foreground)'
              : 'var(--primary)'
          }
        />
        <TopologyControls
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
