'use client';

import '@xyflow/react/style.css';

import { useEffect, useEffectEvent, useMemo } from 'react';
import { RotateCcw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import {
  Background,
  BaseEdge,
  ControlButton,
  Controls,
  EdgeLabelRenderer,
  Handle,
  Position,
  ReactFlow,
  useReactFlow,
  useViewportStore,
  useViewport,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeProps,
} from '@xyflow/react';

import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  nodeIcons,
  topologyLinkNodes,
  statusTone,
  topologyPath,
  topologyProtocol,
  topologyRtt,
} from './topology-display';
import {
  linkAnchor,
  linkPorts,
  parallelLanes,
  topologyCurve,
  topologyLabelAnchors,
} from './topology-link-path';
import { topologyLayout } from './topology-layout';

type InventoryNode = Node<{ item: TopologyNode }, 'topologyNode'>;
type GroupNode = Node<{ title: string }, 'topologyGroup'>;
type GraphNode = InventoryNode | GroupNode;
type GraphEdge = Edge<
  { lane: number; anchor?: number; dimmed: boolean },
  'topologyLink'
>;

function TopologyGroup({ data }: NodeProps<GroupNode>) {
  return (
    <div
      aria-hidden='true'
      title={data.title}
      className='size-full truncate rounded-lg border border-dashed border-border bg-muted/30 px-3 py-2 text-xs font-medium text-muted-foreground'
    >
      {data.title}
    </div>
  );
}

function TopologyGraphEdge(props: EdgeProps<GraphEdge>) {
  const [path, x, y] = topologyCurve(
    props,
    props.data?.lane ?? 0,
    props.data?.anchor,
  );
  return (
    <>
      <BaseEdge id={props.id} path={path} style={props.style} />
      {props.label && (
        <EdgeLabelRenderer>
          <span
            aria-hidden='true'
            className={cn(
              'topology-rtt absolute z-10 rounded border border-border bg-card px-1 py-0.5 text-[11px] leading-none tabular-nums whitespace-nowrap text-card-foreground',
              props.data?.dimmed && 'text-muted-foreground/50',
            )}
            style={{ left: x, top: y, transform: 'translate(-50%, -50%)' }}
          >
            {props.label}
          </span>
        </EdgeLabelRenderer>
      )}
    </>
  );
}

function TopologyGraphNode({ data, selected }: NodeProps<InventoryNode>) {
  const t = useTranslations('networkTopology');
  const item = data.item;
  const Icon = nodeIcons[item.kind];
  return (
    <div
      className={cn(
        'h-full w-full rounded-lg border border-dashed bg-card px-3 py-2 text-card-foreground transition-colors',
        statusTone(item.status) === 'success' &&
          item.kind !== 'controller' &&
          'border-success/60 bg-success/5',
        statusTone(item.status) === 'warning' &&
          'border-warning/60 bg-warning/5',
        selected && 'border-primary bg-accent ring-1 ring-primary',
        item.status === 'offline' && 'grayscale bg-muted text-muted-foreground',
      )}
    >
      {[Position.Left, Position.Right, Position.Top, Position.Bottom].flatMap(
        (side) =>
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
          {[
            t(`kind.${item.kind}`),
            item.region,
            item.access &&
              t.has(`access.${item.access}`) &&
              t(`access.${item.access}`),
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      </div>
    </div>
  );
}

const nodeTypes = {
  topologyNode: TopologyGraphNode,
  topologyGroup: TopologyGroup,
};
const edgeTypes = { topologyLink: TopologyGraphEdge };
const minZoom = 0.16;

const fitOptions = { padding: 0.07, minZoom, maxZoom: 1 } as const;

function TopologyControls({
  scopeKey,
  onReset,
}: {
  scopeKey: string;
  onReset: () => void;
}) {
  const t = useTranslations('networkTopology');
  const { fitView, viewportInitialized } = useReactFlow();
  const width = useViewportStore((v) => v.width);
  const height = useViewportStore((v) => v.height);
  const { zoom } = useViewport();
  const refit = useEffectEvent(() => void fitView(fitOptions));
  useEffect(() => {
    if (viewportInitialized && width && height) refit();
  }, [viewportInitialized, width, height, scopeKey]);
  return (
    <Controls
      position='bottom-left'
      orientation='horizontal'
      showInteractive={false}
      fitViewOptions={fitOptions}
    >
      <ControlButton
        aria-label={t('resetLayout')}
        title={t('resetLayout')}
        onClick={() => {
          onReset();
          void fitView(fitOptions);
        }}
      >
        <RotateCcw aria-hidden='true' style={{ fill: 'none' }} />
      </ControlButton>
      <span
        aria-hidden='true'
        className='ml-2 self-center text-xs tabular-nums text-muted-foreground'
      >
        {Math.round(zoom * 100)}%
      </span>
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
  showAllLatency,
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
  showAllLatency: boolean;
  onClearSelection: () => void;
  onSelectNode: (id: string) => void;
  onSelectLink: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  const { layoutNodes, groupNodes } = useMemo(() => {
    const visible = inventory.filter((item) => visibleIds.has(item.id));
    const { positions, bounds } = topologyLayout(visible, {
      untagged: t('untagged'),
      endpoints: t('endpoints'),
    });
    return {
      layoutNodes: visible.map((item): InventoryNode => {
        const box = positions.get(item.id)!;
        return {
          id: item.id,
          type: 'topologyNode',
          position: { x: box.x, y: box.y },
          width: box.width,
          height: box.height,
          zIndex: 3,
          data: { item },
          ariaLabel: [
            item.name,
            t(`kind.${item.kind}`),
            item.region,
            item.status === 'offline' && t('status.offline'),
          ]
            .filter(Boolean)
            .join(' · '),
        };
      }),
      groupNodes: bounds.map(
        (box): GroupNode => ({
          id: box.id,
          type: 'topologyGroup',
          position: { x: box.x, y: box.y },
          width: box.width,
          height: box.height,
          data: { title: box.title },
          selectable: false,
          focusable: false,
          draggable: false,
          style: { pointerEvents: 'none' },
        }),
      ),
    };
  }, [inventory, t, visibleIds]);
  const { positionedLinks, anchors } = useMemo(() => {
    const boxes = layoutNodes.map(({ id, position, width, height, data }) => ({
      id,
      kind: data.item.kind,
      ...position,
      width: width ?? 0,
      height: height ?? 0,
    }));
    const byId = new Map(boxes.map((box) => [box.id, box]));
    const lanes = parallelLanes(links);
    const positionedLinks = links.flatMap((link) => {
      const source = byId.get(link.source);
      const target = byId.get(link.target);
      if (!source || !target) return [];
      const [from, toDefault] = linkPorts(
        source,
        target,
        source.kind !== 'edge' || target.kind !== 'edge',
      );
      // A lower Edge in a stack receives the controller link on its inner
      // side, so the dashed path does not run through the card above it.
      const entersStack =
        source.kind === 'controller' &&
        target.kind === 'edge' &&
        boxes.some(
          (box) =>
            box.kind === 'edge' && box.x === target.x && box.y < target.y,
        );
      const to = entersStack
        ? source.x > target.x
          ? Position.Right
          : Position.Left
        : toDefault;
      const a = linkAnchor(source, from);
      const b = linkAnchor(target, to);
      return [
        {
          link,
          from,
          to,
          id: link.id,
          lane: lanes.get(link.id) ?? 0,
          text: link.rtt_ms == null ? '' : topologyRtt(t, link.rtt_ms),
          curve: {
            sourcePosition: from,
            targetPosition: to,
            sourceX: a.x,
            targetX: b.x,
            sourceY: a.y,
            targetY: b.y,
          },
        },
      ];
    });
    return {
      positionedLinks,
      anchors: topologyLabelAnchors(
        positionedLinks.filter((link) => link.text),
        boxes,
      ),
    };
  }, [layoutNodes, links, t]);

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
  const nodes: GraphNode[] = [
    ...groupNodes,
    ...layoutNodes.map((node) => ({
      ...node,
      selected: node.id === selectedId,
      style: { opacity: focusing && !relatedNodes.has(node.id) ? 0.45 : 1 },
    })),
  ];
  const edges = positionedLinks.map(
    ({ link, from, to, lane, text }): GraphEdge => {
      const anchor = anchors.get(link.id);
      const selected = link.id === selectedLinkId;
      const focused = relatedLinks.has(link.id);

      const heartbeat = link.protocol === 'heartbeat';
      const protocol = topologyProtocol(t, link.protocol);
      const state = t(`status.${link.status}`);
      const label = text
        ? `${protocol} · ${text}`
        : [protocol, state].filter(Boolean).join(' · ');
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
        sourceHandle: from + '-source',
        targetHandle: to + '-target',
        source: link.source,
        target: link.target,
        type: 'topologyLink',
        data: { lane, anchor, dimmed: focusing && !focused },
        selected,
        zIndex: selected ? 2 : focused ? 1 : 0,
        ariaLabel: `${topologyPath(link, names)} · ${label}`,
        style: {
          stroke,
          strokeWidth: focused ? 2.8 : heartbeat ? 1 : 1.7,
          opacity:
            focusing && !focused ? 0.23 : heartbeat && !focused ? 0.55 : 1,
          strokeDasharray: heartbeat
            ? '4 5'
            : link.status === 'connected'
              ? undefined
              : link.status === 'failed'
                ? '6 4'
                : '2 4',
        },
        label:
          text &&
          (selected ||
            (anchor != null && (showAllLatency || !focusing || focused)))
            ? text
            : undefined,
      };
    },
  );

  return (
    <div
      className='absolute inset-0 overflow-hidden bg-muted/20'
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
        nodesDraggable={false}
        selectNodesOnDrag={false}
        nodeDragThreshold={4}
        nodesConnectable={false}
        connectOnClick={false}
        zoomOnDoubleClick={false}
        zoomOnScroll={false}
        preventScrolling={false}
        deleteKeyCode={null}
        onNodesChange={(changes) => {
          const selected = changes
            .getByType('select')
            .find((change) => change.selected);
          if (selected?.type === 'select' && selected.id !== selectedId)
            onSelectNode(selected.id);
        }}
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
        <TopologyControls
          scopeKey={JSON.stringify([
            ...nodes.map(({ id, position }) => [id, position]),
          ])}
          onReset={onClearSelection}
        />
      </ReactFlow>
    </div>
  );
}
