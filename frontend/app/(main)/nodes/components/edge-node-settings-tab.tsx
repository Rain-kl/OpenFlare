'use client';

import { useRouter } from 'next/navigation';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import {
  Activity,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  Upload,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ConfirmDialog } from '@/components/common';
import { Button } from '@/components/ui/button';
import { NodeService, type NodeItem } from '@/lib/services/openflare';

import { AgentUpdateDialog } from './agent-update-dialog';
import { InstallCommand } from './install-command';
import { NodeEditorDialog } from './node-editor-dialog';
import { NodeSectionCard } from './node-detail-primitives';
import {
  NodeQuarantineDialog,
  NodeSecuritySection,
} from './node-security-section';
import { getErrorMessage } from './node-utils';

const nodesQueryKey = ['openflare', 'nodes'];

export function EdgeNodeSettingsTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const tc = useTranslations('common');
  const router = useRouter();
  const queryClient = useQueryClient();
  const [editorOpen, setEditorOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [upgradeOpen, setUpgradeOpen] = useState(false);
  const [quarantineOpen, setQuarantineOpen] = useState(false);
  const [unquarantineOpen, setUnquarantineOpen] = useState(false);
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

  const forceSyncMutation = useMutation({
    mutationFn: () => NodeService.requestForceSync(node.id),
    onSuccess: async (updated) => {
      toast.success(t('edge.toastForceSync', { name: updated.name }));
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

  const unquarantineMutation = useMutation({
    mutationFn: () => NodeService.unquarantine(node.id),
    onSuccess: async () => {
      toast.success(t('security.unquarantineSuccess'));
      setUnquarantineOpen(false);
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const deleteMutation = useMutation({
    mutationFn: () => NodeService.deleteNode(node.id),
    onSuccess: async () => {
      toast.success(t('edge.toastDeleted'));
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
      router.push('/nodes');
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  return (
    <div className='space-y-6'>
      <NodeSectionCard title={t('edge.actionsTitle')}>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            variant='outline'
            size='sm'
            className='h-8'
            onClick={() => setEditorOpen(true)}
          >
            {t('edit')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            className='h-8'
            disabled={forceSyncMutation.isPending || isQuarantined}
            onClick={() => forceSyncMutation.mutate()}
          >
            <RotateCcw className='size-3.5 mr-1.5' />
            {forceSyncMutation.isPending ? t('syncing') : t('forceSync')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            className='h-8'
            disabled={isQuarantined}
            onClick={() => setUpgradeOpen(true)}
          >
            <Upload data-icon='inline-start' />
            {t('edge.upgrade')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            className='h-8'
            disabled={restartMutation.isPending || isQuarantined}
            onClick={() => restartMutation.mutate()}
          >
            {restartMutation.isPending
              ? t('dispatching')
              : t('edge.restartEdge')}
          </Button>
          {isQuarantined ? (
            <Button
              variant='outline'
              size='sm'
              className='h-8'
              disabled={unquarantineMutation.isPending}
              onClick={() => setUnquarantineOpen(true)}
            >
              <ShieldCheck className='size-3.5 mr-1.5' />
              {t('security.unquarantineAction')}
            </Button>
          ) : (
            <Button
              variant='outline'
              size='sm'
              className='h-8 text-destructive hover:text-destructive'
              onClick={() => setQuarantineOpen(true)}
            >
              <ShieldAlert className='size-3.5 mr-1.5' />
              {t('security.quarantineAction')}
            </Button>
          )}
          <Button
            variant='outline'
            size='sm'
            className='h-8 text-destructive hover:text-destructive'
            onClick={() => setDeleteOpen(true)}
          >
            <Trash2 className='size-3.5 mr-1.5' />
            {t('delete')}
          </Button>
        </div>
      </NodeSectionCard>
      {isQuarantined ? (
        <div className='rounded-md border border-dashed p-6 text-sm text-muted-foreground'>
          {t('security.quarantinedNoInstall')}
        </div>
      ) : (
        <InstallCommand node={node} />
      )}
      <NodeSecuritySection node={node} />

      <NodeSectionCard
        title={t('edge.runtimeMessages')}
        description={t('edge.runtimeMessagesDesc')}
      >
        <div className='space-y-4 text-sm'>
          <div>
            <p className='mb-2 text-xs font-medium uppercase tracking-wide text-muted-foreground'>
              {t('edge.openrestyMessage')}
            </p>
            <p className='rounded-lg border border-dashed bg-muted/30 px-3 py-3 leading-6 break-words whitespace-pre-wrap'>
              {node.openresty_message || t('edge.noExtraError')}
            </p>
          </div>
          {node.restart_openresty_requested ? (
            <div className='flex items-center gap-2 text-sm text-warning'>
              <Activity className='size-4' />
              {t('edge.restartPending')}
            </div>
          ) : null}
        </div>
      </NodeSectionCard>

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
            upgradeMutation.mutate({
              channel,
              tag_name: release.tag_name,
            });
          }
        }}
      />

      <NodeQuarantineDialog
        node={node}
        open={quarantineOpen}
        onOpenChange={setQuarantineOpen}
        onQuarantined={() =>
          void queryClient.invalidateQueries({ queryKey: nodesQueryKey })
        }
      />

      <ConfirmDialog
        open={unquarantineOpen}
        onOpenChange={setUnquarantineOpen}
        title={t('security.unquarantineTitle')}
        description={t('security.unquarantineDesc', { name: node.name })}
        confirmLabel={t('security.unquarantineConfirm')}
        cancelLabel={tc('cancel')}
        tone='default'
        loading={unquarantineMutation.isPending}
        onConfirm={() => unquarantineMutation.mutate()}
      />

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: node.name })}
        confirmLabel={
          deleteMutation.isPending ? t('deleting') : t('confirmDelete')
        }
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
      />
    </div>
  );
}
