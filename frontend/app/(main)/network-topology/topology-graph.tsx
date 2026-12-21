'use client';

import '@xyflow/react/style.css';
import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import {
  Hand,
  LayoutGrid,
  Minus,
  Mouse,
  Move,
  Plus,
  Scan,
  Undo2,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import {
  Background,
  BaseEdge,
  EdgeLabelRenderer,
  Handle,
  MiniMap,
  Panel,
  Position,
  ReactFlow,
  useReactFlow,
  useViewportStore,
  useViewport,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeProps,
  type XYPosition,
} from '@xyflow/react';
import { StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import { useUser } from '@/contexts/user-context';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import {
  TopologyDevice,
  statusTone,
  topologyPath,
  topologyProtocol,
  topologyRtt,
} from './topology-display';
import {
  linkGeometry,
  desktopSize,
  mobileSize,
  parallelLanes,
  topologyCurve,
  topologyLabelAnchors,
} from './topology-link-path';

type InventoryNode = Node<
  { item: TopologyNode; status: string },
  'topologyNode'
>;
type GraphEdge = Edge<
  { lane: number; anchor?: number; activate: () => void },
  'topologyLink'
>;

function TopologyGraphNode({
  data,
  selected,
  height,
}: NodeProps<InventoryNode>) {
  const { item } = data;
  const { width, radius } =
    height === mobileSize.height ? mobileSize : desktopSize;
  const t = useTranslations('networkTopology');

  const subtitle = [
    (item.kind !== 'edge' || !item.region) && t(`kind.${item.kind}`),
    item.region,
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <div className='flex size-full flex-col items-center text-foreground'>
      {[Position.Left, Position.Right, Position.Top, Position.Bottom].flatMap(
        (side) =>
          (['source', 'target'] as const).map((type) => (
            <Handle
              key={side + type}
              id={side + '-' + type}
              position={side}
              type={type}
              style={
                side === Position.Left || side === Position.Right
                  ? { top: radius, [side]: width / 2 - radius }
                  : undefined
              }
              className='invisible'
            />
          )),
      )}
      <div
        className={cn(
          'shrink-0 rounded-full hover:bg-primary/5',
          selected &&
            'bg-primary/10 outline-2 outline-dashed outline-primary/65',
          item.status === 'offline' && 'grayscale',
        )}
        style={{ width: radius * 2, height: radius * 2 }}
      >
        <TopologyDevice kind={item.kind} />
      </div>
      <div
        className={cn(
          'flex max-w-full items-center gap-1 rounded bg-background px-1 text-[17px] leading-6 font-semibold tracking-tight',
          selected && 'text-primary',
        )}
      >
        <StatusBadge
          dot
          tone={statusTone(item.status)}
          className='shrink-0 border-0 bg-transparent! p-0 [&>span]:size-2'
        >
          <span className='sr-only'>{data.status}</span>
        </StatusBadge>
        <span title={item.name} className='truncate'>
          {item.name}
        </span>
      </div>
      <span
        title={subtitle}
        className='max-w-full truncate rounded bg-background px-1 text-[13px] leading-5 text-muted-foreground'
      >
        {subtitle}
      </span>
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
      <g
        stroke={props.style?.stroke}
        strokeWidth={1.6}
        fill='var(--background)'
      >
        <circle cx={props.sourceX} cy={props.sourceY} r={3} />
        <circle cx={props.targetX} cy={props.targetY} r={3} />
      </g>
      {props.label && (
        <EdgeLabelRenderer>
          <button
            type='button'
            tabIndex={-1}
            onClick={props.data?.activate}
            className='nodrag nopan pointer-events-auto absolute z-10 cursor-pointer rounded-md border bg-background px-2 py-0.5 text-[13px] leading-[18px] font-medium whitespace-nowrap text-foreground tabular-nums hover:text-primary'
            style={{
              left: x,
              top: y,
              transform: 'translate(-50%, -50%)',
              borderColor: `color-mix(in srgb, ${props.style?.stroke} 35%, var(--background))`,
            }}
          >
            {props.label}
          </button>
        </EdgeLabelRenderer>
      )}
    </>
  );
}
const nodeTypes = { topologyNode: TopologyGraphNode };
const edgeTypes = { topologyLink: TopologyGraphEdge };
const minZoom = 0.12;
const fitOptions = {
  padding: { x: '24px', y: '64px' },
  minZoom,
  maxZoom: 1.3,
} as const;
const colors = {
  controller: 'var(--foreground)',
  edge: 'var(--info)',
  compute: 'var(--success)',
  connector: 'var(--primary)',
};

function TopologyControls({
  scopeKey,
  undo,
  onReset,
}: {
  scopeKey: string;
  undo?: () => void;
  onReset: () => void;
}) {
  const t = useTranslations('networkTopology');
  const { fitView, viewportInitialized, zoomIn, zoomOut, zoomTo } =
    useReactFlow();
  const w = useViewportStore((v) => v.width);
  const h = useViewportStore((v) => v.height);
  const { zoom } = useViewport();
  const refit = useEffectEvent(() => void fitView(fitOptions));
  useEffect(() => {
    if (viewportInitialized && w && h) refit();
  }, [viewportInitialized, w, h, scopeKey]);
  return (
    <>
      <Panel
        position='bottom-left'
        className='flex items-center rounded-lg border border-dashed bg-card p-1'
      >
        <Button
          size='icon-sm'
          variant='ghost'
          title={t('zoomOut')}
          aria-label={t('zoomOut')}
          onClick={() => void zoomOut()}
        >
          <Minus />
        </Button>
        <Button
          size='sm'
          variant='ghost'
          className='w-14 tabular-nums'
          onClick={() => void zoomTo(1)}
        >
          {Math.round(zoom * 100)}%
        </Button>
        <Button
          size='icon-sm'
          variant='ghost'
          title={t('zoomIn')}
          aria-label={t('zoomIn')}
          onClick={() => void zoomIn()}
        >
          <Plus />
        </Button>
        <Button
          size='icon-sm'
          variant='ghost'
          title={t('fitView')}
          aria-label={t('fitView')}
          onClick={() => void fitView(fitOptions)}
        >
          <Scan />
        </Button>
        <Button
          size='icon-sm'
          variant='ghost'
          title={t('undo')}
          aria-label={t('undo')}
          disabled={!undo}
          onClick={undo}
        >
          <Undo2 />
        </Button>
        <Button
          size='sm'
          variant='ghost'
          title={t('resetLayout')}
          aria-label={t('resetLayout')}
          onClick={onReset}
        >
          <LayoutGrid />
          <span className='hidden sm:inline'>{t('autoLayout')}</span>
        </Button>
      </Panel>
      {w > 1000 && zoom <= 1.35 && (
        <Panel
          position='bottom-center'
          className='pointer-events-none! flex items-center gap-2 py-3 text-xs text-muted-foreground [&_svg]:size-3.5'
        >
          <Move />
          {t('dragNode')}
          <Hand className='ml-2' />
          {t('pan')}
          <Mouse className='ml-2' />
          {t('wheel')}
        </Panel>
      )}
      {w > 780 && h > 460 && (
        <MiniMap<InventoryNode>
          pannable
          zoomable
          nodeColor={(n) => colors[n.data.item.kind]}
          bgColor='var(--card)'
          maskColor='color-mix(in srgb, var(--primary) 10%, transparent)'
          maskStrokeColor='var(--primary)'
          maskStrokeWidth={1}
          className='overflow-hidden rounded-lg border border-dashed'
          nodeBorderRadius={22}
          style={{ width: 134, height: 82 }}
        />
      )}
    </>
  );
}

type Positions = Map<string, XYPosition>;
function readLayout(key: string): Positions {
  try {
    const entries: Positions = new Map(
      JSON.parse(localStorage.getItem(key) ?? '[]'),
    );
    for (const [id, pos] of entries)
      if (
        typeof id !== 'string' ||
        !Number.isFinite(pos.x) ||
        !Number.isFinite(pos.y)
      )
        entries.delete(id);
    return entries;
  } catch {
    return new Map();
  }
}

interface GraphProps {
  inventory: TopologyNode[];
  visibleIds: Set<string>;
  relatedIds?: Set<string>;
  positions: Positions;
  mobile: boolean;
  links: TopologyLink[];
  names: ReadonlyMap<string, string>;
  selectedId?: string;
  selectedLinkId?: string;
  showLatency: boolean;
  onClearSelection: () => void;
  onSelectNode: (id: string) => void;
  onSelectLink: (id: string) => void;
}
export function TopologyGraph(props: GraphProps) {
  const { user } = useUser();
  const storageKey = `openflare.topology.${user?.id}.${props.mobile ? 'mobile' : 'desktop'}`;
  return <Canvas key={storageKey} {...props} storageKey={storageKey} />;
}

function Canvas({
  inventory,
  visibleIds,
  relatedIds,
  positions,
  mobile,
  links,
  names,
  selectedId,
  selectedLinkId,
  showLatency,
  onClearSelection,
  onSelectNode,
  onSelectLink,
  storageKey,
}: GraphProps & { storageKey: string }) {
  const t = useTranslations('networkTopology');
  const { width, height } = mobile ? mobileSize : desktopSize;
  const [saved, setSaved] = useState(() => readLayout(storageKey));
  const [draft, setDraft] = useState<Positions>();
  const [history, setHistory] = useState<Positions[]>([]);
  const [revision, setRevision] = useState(0);
  const overrides = draft ?? saved;
  const apply = (next: Positions) => {
    setDraft(undefined);
    setSaved(next);
    try {
      if (next.size)
        localStorage.setItem(storageKey, JSON.stringify([...next]));
      else localStorage.removeItem(storageKey);
    } catch {
      /* A blocked storage area should not disable dragging. */
    }
  };
  const commit = (next: Positions) => {
    setHistory((previous) => [...previous.slice(-29), saved]);
    apply(next);
  };
  const undo = history.length
    ? () => {
        apply(history[history.length - 1]);
        setHistory(history.slice(0, -1));
        setRevision((v) => v + 1);
      }
    : undefined;
  const onKey = useEffectEvent((event: KeyboardEvent) => {
    if (
      event.defaultPrevented ||
      event.target instanceof HTMLInputElement ||
      event.target instanceof HTMLTextAreaElement
    )
      return;
    if (
      (event.metaKey || event.ctrlKey) &&
      !event.shiftKey &&
      event.key.toLowerCase() === 'z' &&
      undo
    ) {
      event.preventDefault();
      undo();
    }
  });
  useEffect(() => {
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, []);

  const nodes = useMemo(
    () =>
      inventory
        .filter((item) => visibleIds.has(item.id))
        .map(
          (item): InventoryNode => ({
            id: item.id,
            type: 'topologyNode',
            position: overrides.get(item.id) ?? positions.get(item.id)!,
            width,
            height,
            measured: { width, height },
            style:
              relatedIds && !relatedIds.has(item.id)
                ? { opacity: 0.3 }
                : undefined,
            selected: item.id === selectedId,
            zIndex: 3,
            data: {
              item,
              status: t.has(`status.${item.status}`)
                ? t(`status.${item.status}`)
                : item.status,
            },
            ariaLabel: [
              item.name,
              t(`kind.${item.kind}`),
              item.region,
              item.status === 'offline' && t('status.offline'),
            ]
              .filter(Boolean)
              .join(' · '),
          }),
        ),
    [
      inventory,
      visibleIds,
      relatedIds,
      overrides,
      positions,
      selectedId,
      t,
      height,
      width,
    ],
  );

  const edges = useMemo(() => {
    const byId = new Map(nodes.map((n) => [n.id, n]));
    const lanes = parallelLanes(links);
    const placed = links.flatMap((link) => {
      const a = byId.get(link.source);
      const b = byId.get(link.target);
      if (!a || !b) return [];
      const { start, end, curve } = linkGeometry(a, b, mobile);
      const text =
        link.status !== 'connected'
          ? t(`status.${link.status}`)
          : showLatency && link.rtt_ms != null
            ? topologyRtt(t, link.rtt_ms)
            : '';
      return [
        {
          id: link.id,
          link,
          start,
          end,
          text,
          lane: lanes.get(link.id) ?? 0,
          curve,
        },
      ];
    });
    const anchors = topologyLabelAnchors(
      placed.filter((l) => l.text),
      nodes.map((n) => ({ ...n.position, width, height })),
    );
    return placed.map(({ link, start, end, lane, text }): GraphEdge => {
      const heartbeat = link.protocol === 'heartbeat';
      const selected = link.id === selectedLinkId;
      const stroke =
        heartbeat && link.status === 'connected'
          ? 'var(--muted-foreground)'
          : {
              connected: 'var(--success)',
              failed: 'var(--destructive)',
              candidate: 'var(--warning)',
              stale: 'var(--warning)',
            }[link.status];
      const anchor = anchors.get(link.id);
      return {
        id: link.id,
        type: 'topologyLink',
        source: link.source,
        target: link.target,
        sourceHandle: start + '-source',
        targetHandle: end + '-target',
        selected,
        data: { lane, anchor, activate: () => onSelectLink(link.id) },
        label: anchor != null ? text : undefined,
        ariaLabel: [
          topologyPath(link, names),
          topologyProtocol(t, link.protocol),
          t(`status.${link.status}`),
          link.rtt_ms != null && topologyRtt(t, link.rtt_ms),
        ]
          .filter(Boolean)
          .join(' · '),
        style: {
          stroke,
          strokeWidth: selected ? 3 : heartbeat ? 1.7 : 2,
          strokeLinecap: 'round',
          opacity: heartbeat ? 0.62 : 0.86,
          strokeDasharray:
            heartbeat || link.status !== 'connected' ? '5 6' : undefined,
        },
      };
    });
  }, [
    nodes,
    links,
    selectedLinkId,
    showLatency,
    t,
    names,
    mobile,
    height,
    width,
    onSelectLink,
  ]);

  return (
    <div
      className='absolute inset-0 overflow-hidden bg-muted/15'
      onKeyDown={(e) => {
        if (e.key === 'Escape') onClearSelection();
      }}
    >
      <ReactFlow
        aria-label={t('graph')}
        elevateEdgesOnSelect={false}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        nodes={nodes}
        edges={edges}
        fitView
        fitViewOptions={fitOptions}
        minZoom={minZoom}
        maxZoom={3}
        nodesDraggable
        selectNodesOnDrag={false}
        nodeDragThreshold={4}
        nodesConnectable={false}
        connectOnClick={false}
        zoomOnDoubleClick={false}
        zoomOnScroll
        zoomOnPinch
        preventScrolling
        deleteKeyCode={null}
        onNodesChange={(changes) => {
          const moves = changes.getByType('position');
          if (moves.length) {
            const next = new Map(overrides);
            for (const move of moves)
              if (move.position) next.set(move.id, move.position);
            if (moves.some((m) => m.dragging)) setDraft(next);
            else commit(next);
            return;
          }
          const selected = changes.getByType('select').find((c) => c.selected);
          if (selected && selected.id !== selectedId) onSelectNode(selected.id);
        }}
        onPaneClick={onClearSelection}
        onNodeClick={(_, n) => onSelectNode(n.id)}
        onEdgeClick={(_, edge) => onSelectLink(edge.id)}
        onEdgesChange={(changes) => {
          const selected = changes.getByType('select').find((c) => c.selected);
          if (selected && selected.id !== selectedLinkId)
            onSelectLink(selected.id);
        }}
      >
        <Background gap={22} color='var(--border)' size={1} />
        <TopologyControls
          scopeKey={JSON.stringify([
            revision,
            ...nodes.map((n) => n.id).sort(),
          ])}
          undo={undo}
          onReset={() => {
            if (saved.size) commit(new Map());
            setRevision((v) => v + 1);
          }}
        />
      </ReactFlow>
    </div>
  );
}
