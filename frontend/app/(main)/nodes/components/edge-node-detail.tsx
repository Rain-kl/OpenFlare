'use client';

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Pencil, Power, RefreshCw, Server, Upload } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { NodeService, type NodeItem } from '@/lib/services/openflare';

import { AgentUpdateDialog } from './agent-update-dialog';
import { EdgeNodeProxyTab } from './edge-node-proxy-tab';
import { EdgeNodeSettingsTab } from './edge-node-settings-tab';
import { EdgeNodeTunnelTab } from './edge-node-tunnel-tab';
import { NodeDetailShell } from './node-detail-shell';
import { NodeEditorDialog } from './node-editor-dialog';
import { NodeHostResources } from './node-host-resources';
import { nodeObservabilityKey } from './node-observability-query';
import { NodePingPanel } from './node-ping-panel';
import { NodeRuntimeLogs } from './node-runtime-logs';
import {
  getErrorMessage,
  getNodeStatusLabel,
  getNodeStatusTone,
  getOpenrestyStatusLabel,
  getOpenrestyStatusTone,
} from './node-utils';

const nodesQueryKey = ['openflare', 'nodes'];

export function EdgeNodeDetail({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const rt = useTranslations('runtime');
  const queryClient = useQueryClient();
  const [editorOpen, setEditorOpen] = useState(false);
  const [upgradeOpen, setUpgradeOpen] = useState(false);
  const isQuarantined = node.status === 'quarantined';

  const saveMutation = useMutation({
    mutationFn: (payload: Parameters<typeof NodeService.updateNode>[1]) =>
      NodeService.updateNode(node.id, payload),
    onSuccess: async () => {
      toast.success(t('edge.toastUpdated'));
      setEditorOpen(false);
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const upgradeMutation = useMutation({
    mutationFn: (
      payload: Parameters<typeof NodeService.requestAgentUpdate>[1],
    ) => NodeService.requestAgentUpdate(node.id, payload),
    onSuccess: async (updated) => {
      toast.success(t('edge.toastUpgrade', { tag: updated.update_tag }));
      setUpgradeOpen(false);
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const restartMutation = useMutation({
    mutationFn: () => NodeService.requestEdgeRestart(node.id),
    onSuccess: async (updated) => {
      toast.success(t('edge.toastRestart', { name: updated.name }));
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const handleRefresh = () => {
    void Promise.all([
      queryClient.invalidateQueries({ queryKey: nodesQueryKey }),
      queryClient.invalidateQueries({
        queryKey: nodeObservabilityKey(node.id),
      }),
      queryClient.invalidateQueries({
        queryKey: ['openflare', 'node-load-metrics', node.id],
      }),
      queryClient.invalidateQueries({
        queryKey: ['openflare', 'node-ping-records', node.id],
      }),
    ]);
  };

  return (
    <>
      <NodeDetailShell
        icon={Server}
        title={node.name}
        typeLabel={rt('node_type_edge')}
        statusBadges={[
          {
            label: getNodeStatusLabel(node.status, t),
            tone: getNodeStatusTone(node.status),
          },
          {
            label: getOpenrestyStatusLabel(node.openresty_status, t),
            tone: getOpenrestyStatusTone(node.openresty_status),
          },
          ...(node.owner_user_id === '0'
            ? [{ label: t('unownedBadge'), tone: 'warning' as const }]
            : []),
        ]}
        actions={
          <>
            <Button variant='outline' size='sm' onClick={handleRefresh}>
              <RefreshCw data-icon='inline-start' />
              {t('refresh')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={restartMutation.isPending || isQuarantined}
              onClick={() => restartMutation.mutate()}
            >
              <Power data-icon='inline-start' />
              {restartMutation.isPending
                ? t('dispatching')
                : t('edge.restartEdge')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={isQuarantined}
              onClick={() => setUpgradeOpen(true)}
            >
              <Upload data-icon='inline-start' />
              {t('edge.upgrade')}
            </Button>
            <Button
              variant='secondary'
              size='sm'
              onClick={() => setEditorOpen(true)}
            >
              <Pencil data-icon='inline-start' />
              {t('edit')}
            </Button>
          </>
        }
        panels={{
          overview: (
            <div className='space-y-6'>
              <NodeHostResources nodeId={node.id} />
              <NodePingPanel nodeId={node.id} />
            </div>
          ),
          proxy: <EdgeNodeProxyTab node={node} />,
          tunnel: <EdgeNodeTunnelTab node={node} />,
          settings: <EdgeNodeSettingsTab node={node} />,
          logs: <NodeRuntimeLogs key={node.id} nodeId={node.id} />,
        }}
      />
      <NodeEditorDialog
        open={editorOpen}
        node={node}
        submitting={saveMutation.isPending}
        onClose={() => setEditorOpen(false)}
        onSubmit={async (payload) => {
          await saveMutation.mutateAsync(payload);
        }}
      />
      <AgentUpdateDialog
        open={upgradeOpen}
        node={node}
        submitting={upgradeMutation.isPending}
        onClose={() => setUpgradeOpen(false)}
        onConfirm={(release, channel) => {
          if (release?.tag_name) {
            upgradeMutation.mutate({ channel, tag_name: release.tag_name });
          }
        }}
      />
    </>
  );
}
