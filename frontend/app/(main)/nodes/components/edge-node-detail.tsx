'use client';

import { useQueryClient } from '@tanstack/react-query';
import { RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import type { NodeItem } from '@/lib/services/openflare';

import { EdgeNodeProxyTab } from './edge-node-proxy-tab';
import { EdgeNodeSettingsTab } from './edge-node-settings-tab';
import { NodeDetailShell } from './node-detail-shell';
import { NodeHostResources } from './node-host-resources';
import { nodeObservabilityKey } from './node-observability-query';
import { NodePingPanel } from './node-ping-panel';
import { NodeRuntimeLogs } from './node-runtime-logs';
import {
  getNodeStatusLabel,
  getNodeStatusTone,
  getOpenrestyStatusLabel,
  getOpenrestyStatusTone,
} from './node-utils';

export function EdgeNodeDetail({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const rt = useTranslations('runtime');
  const queryClient = useQueryClient();

  const handleRefresh = () => {
    void Promise.all([
      queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] }),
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
    <NodeDetailShell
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
      ]}
      actions={
        <Button variant='outline' size='sm' onClick={handleRefresh}>
          <RefreshCw data-icon='inline-start' />
          {t('refresh')}
        </Button>
      }
      panels={{
        overview: (
          <div className='space-y-6'>
            <NodeHostResources nodeId={node.id} />
            <NodePingPanel nodeId={node.id} />
          </div>
        ),
        proxy: <EdgeNodeProxyTab node={node} />,
        settings: <EdgeNodeSettingsTab node={node} />,
        logs: <NodeRuntimeLogs key={node.id} nodeId={node.id} />,
      }}
    />
  );
}
