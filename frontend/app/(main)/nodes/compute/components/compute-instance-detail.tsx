'use client';

import Link from 'next/link';
import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, Cpu, Pencil } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  KeyValueGrid,
  PageContainer,
  PageHeader,
  SectionCard,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { computeInstancesPath } from '@/lib/navigation/openflare-nav';
import {
  NodeService,
  type NodeItem,
  type NodeMutationPayload,
} from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

import { InstallCommand } from '../../components/install-command';
import { NodeEditorDialog } from '../../components/node-editor-dialog';
import { NodeStatusBadge } from '../../components/node-status-badge';
import {
  formatBytes,
  formatMetricCount,
  getErrorMessage,
  getNodeStatusLabel,
  getNodeStatusTone,
  isMeaningfulTime,
} from '../../components/node-utils';

export function ComputeInstanceDetail({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const queryClient = useQueryClient();
  const [editTarget, setEditTarget] = useState<NodeItem | null>(null);
  const update = useMutation({
    mutationFn: (payload: NodeMutationPayload) =>
      NodeService.updateNode(node.id, payload),
    onSuccess: () => {
      setEditTarget(null);
      toast.success(t('updated'));
      void queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });
  const capacity = node.compute_capacity;

  return (
    <PageContainer>
      <Button variant='ghost' size='sm' className='self-start' asChild>
        <Link href={computeInstancesPath}>
          <ArrowLeft data-icon='inline-start' />
          {compute('backToInstances')}
        </Link>
      </Button>
      <PageHeader
        icon={Cpu}
        title={node.name}
        description={compute('standalone')}
        badge={
          <NodeStatusBadge
            label={getNodeStatusLabel(node.status, t)}
            tone={getNodeStatusTone(node.status)}
          />
        }
        actions={
          <Button
            variant='outline'
            size='sm'
            onClick={() => setEditTarget(node)}
          >
            <Pencil data-icon='inline-start' />
            {t('edit')}
          </Button>
        }
      />
      {node.status === 'quarantined' ? (
        <p className='text-sm text-muted-foreground'>
          {t('security.quarantinedNoInstall')}
        </p>
      ) : (
        <InstallCommand node={node} />
      )}
      <SectionCard title={compute('executorResources')}>
        <KeyValueGrid
          columns={3}
          items={[
            { label: compute('instanceVersion'), value: node.version || '—' },
            {
              label: t('edge.lastSeen'),
              value: isMeaningfulTime(node.last_seen_at)
                ? formatDateTime(node.last_seen_at)
                : '—',
            },
            {
              label: compute('networkGroup'),
              value: node.network_group || '—',
            },
            {
              label: compute('cpuMillis'),
              value: formatMetricCount(capacity?.effective_cpu_millis),
            },
            {
              label: compute('memoryAvailable'),
              value: formatBytes(capacity?.memory_available_bytes),
            },
            {
              label: compute('freeSlots'),
              value: capacity
                ? `${capacity.free_invocation_slots} / ${capacity.invocation_slots}`
                : '—',
            },
            {
              label: compute('directEndpoint'),
              value: node.compute_direct_url || t('notConfigured'),
              fullWidth: true,
            },
          ]}
        />
      </SectionCard>
      <NodeEditorDialog
        open={editTarget !== null}
        node={editTarget}
        nodeType='compute_node'
        submitting={update.isPending}
        onClose={() => setEditTarget(null)}
        onSubmit={async (payload) => {
          await update.mutateAsync(payload);
        }}
      />
    </PageContainer>
  );
}
