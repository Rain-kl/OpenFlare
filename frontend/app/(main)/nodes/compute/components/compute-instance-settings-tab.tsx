'use client';

import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Pencil } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { KeyValueGrid, SectionCard } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  NodeService,
  type NodeItem,
  type NodeMutationPayload,
} from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

import { InstallCommand } from '../../components/install-command';
import { NodeEditorDialog } from '../../components/node-editor-dialog';
import { getErrorMessage, isMeaningfulTime } from '../../components/node-utils';

export function ComputeInstanceSettingsTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const queryClient = useQueryClient();
  const [editorOpen, setEditorOpen] = useState(false);
  const update = useMutation({
    mutationFn: (payload: NodeMutationPayload) =>
      NodeService.updateNode(node.id, payload),
    onSuccess: () => {
      setEditorOpen(false);
      toast.success(t('updated'));
      void queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  return (
    <div className='space-y-6'>
      <SectionCard
        title={t('tabDeploymentSettings')}
        action={
          <Button
            variant='outline'
            size='sm'
            onClick={() => setEditorOpen(true)}
          >
            <Pencil data-icon='inline-start' />
            {t('edit')}
          </Button>
        }
      >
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
              label: compute('directEndpoint'),
              value:
                node.compute_direct_url ||
                node.compute_advertised_direct_url ||
                t('notConfigured'),
            },
            {
              label: compute('invokeSocket'),
              value: node.compute_invoke_socket ? (
                <span className='font-mono text-xs wrap-anywhere'>
                  {node.compute_invoke_socket}
                </span>
              ) : (
                '—'
              ),
            },
            {
              label: compute('hostFingerprint'),
              value: node.host_fingerprint ? (
                <span className='font-mono text-xs wrap-anywhere'>
                  {node.host_fingerprint}
                </span>
              ) : (
                '—'
              ),
            },
          ]}
        />
        {(node.compute_direct_url || node.compute_advertised_direct_url)
          ?.trim()
          .toLowerCase()
          .startsWith('http://') && (
          <p className='mt-3 text-xs text-warning'>
            {compute('directEndpointHttpWarning')}
          </p>
        )}
      </SectionCard>
      {node.status === 'quarantined' ? (
        <p className='text-sm text-muted-foreground'>
          {t('security.quarantinedNoInstall')}
        </p>
      ) : (
        <InstallCommand node={node} />
      )}
      <NodeEditorDialog
        open={editorOpen}
        node={node}
        nodeType='compute_node'
        submitting={update.isPending}
        onClose={() => setEditorOpen(false)}
        onSubmit={async (payload) => {
          await update.mutateAsync(payload);
        }}
      />
    </div>
  );
}
