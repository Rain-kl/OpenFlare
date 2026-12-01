'use client';

import '@xyflow/react/dist/style.css';

import { useMemo } from 'react';
import { useTranslations } from 'next-intl';
import {
  Background,
  Controls,
  Handle,
  Position,
  ReactFlow,
  type Edge,
  type Node,
  type NodeProps,
} from '@xyflow/react';
import { useTheme } from 'next-themes';

import { StatusBadge } from '@/components/common';
import type { TopologyLink, TopologyNode } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  accessTone,
  isComputeUnhealthyAccess,
  nodeIcons,
  nodeKinds,
  statusTone,
} from './topology-display';

type GraphNode = Node<{ item: TopologyNode }, 'topologyNode'>;

function TopologyGraphNode({ data, selected }: NodeProps<GraphNode>) {
  const t = useTranslations('networkTopology');
  const item = data.item;
  const Icon = nodeIcons[item.kind];
  return (
    <div
      className={cn(
        'w-48 rounded-lg border border-dashed bg-card px-3 py-2 text-card-foreground transition-colors',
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
            isComputeUnhealthyAccess(item.access)
              ? accessTone(item.access) === 'warning'
                ? 'text-warning'
                : 'text-destructive'
              : accessTone(item.access) === 'success'
                ? 'text-success'
                : 'text-muted-foreground',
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
const fitViewOptions = { maxZoom: 1, padding: 0.2 };

export function TopologyGraph({
  inventory,
  links,
  selectedId,
  selectedLinkId,
  onSelectNode,
  onSelectLink,
}: {
  inventory: TopologyNode[];
  links: TopologyLink[];
  selectedId?: string;
  selectedLinkId?: string;
  onSelectNode: (id: string) => void;
  onSelectLink: (id: string) => void;
}) {
  const t = useTranslations('networkTopology');
  const { resolvedTheme } = useTheme();
  const linked = useMemo(() => {
    const neighbors = new Set<string>();
    for (const link of links) {
      if (link.source === selectedId) neighbors.add(link.target);
      if (link.target === selectedId) neighbors.add(link.source);
    }
    return neighbors;
  }, [links, selectedId]);
  const nodes = useMemo(() => {
    const offsets = new Map<string, number>();
    const columns = nodeKinds.filter((kind) =>
      inventory.some((node) => node.kind === kind),
    );
    return inventory.map((item): GraphNode => {
      const offset = offsets.get(item.kind) ?? 0;
      offsets.set(item.kind, offset + 1);
      return {
        id: item.id,
        type: 'topologyNode',
        position: { x: columns.indexOf(item.kind) * 286, y: offset * 108 },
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
  }, [inventory, linked, selectedId, t]);
  const edges = useMemo(() => {
    const names = new Map(inventory.map((item) => [item.id, item.name]));
    return links.flatMap((link): Edge[] => {
      if (!names.has(link.source) || !names.has(link.target)) return [];
      const selected = link.id === selectedLinkId;
      const focused =
        selected || link.source === selectedId || link.target === selectedId;
      const color =
        link.status === 'connected'
          ? 'var(--color-success)'
          : link.status === 'failed'
            ? 'var(--color-destructive)'
            : 'var(--color-muted-foreground)';
      const label =
        link.rtt_ms != null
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
          type: 'smoothstep',
          selected,
          ariaLabel: `${names.get(link.source)} → ${names.get(link.target)} · ${link.protocol.toUpperCase()} · ${label}`,
          style: {
            stroke: color,
            strokeWidth: focused ? 2.4 : 1.4,
            opacity: selectedId && !focused ? 0.24 : 1,
            strokeDasharray: link.status === 'connected' ? undefined : '5 4',
          },
          label:
            focused || (!selectedId && inventory.length <= 30)
              ? label
              : undefined,
          labelStyle: { fill: 'var(--foreground)', fontSize: 11 },
          labelBgStyle: { fill: 'var(--card)', fillOpacity: 1 },
          labelBgPadding: [5, 3],
          labelBgBorderRadius: 4,
        },
      ];
    });
  }, [inventory, links, selectedId, selectedLinkId, t]);

  return (
    <div className='h-[min(63vh,720px)] min-h-80 w-full overflow-hidden rounded-lg border border-dashed bg-muted/20'>
      <ReactFlow
        aria-label={t('graph')}
        nodeTypes={nodeTypes}
        nodes={nodes}
        edges={edges}
        colorMode={resolvedTheme === 'dark' ? 'dark' : 'light'}
        fitView
        fitViewOptions={fitViewOptions}
        minZoom={0.16}
        maxZoom={1.6}
        nodesDraggable={false}
        nodesConnectable={false}
        connectOnClick={false}
        zoomOnDoubleClick={false}
        zoomOnScroll={false}
        deleteKeyCode={null}
        onlyRenderVisibleElements
        onNodeClick={(_, node) => onSelectNode(node.id)}
        onEdgeClick={(_, edge) => onSelectLink(edge.id)}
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
