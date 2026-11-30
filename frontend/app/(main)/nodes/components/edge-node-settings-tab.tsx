'use client';

import { useRouter } from 'next/navigation';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import {
  Activity,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ConfirmDialog } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { NodeService, type NodeItem } from '@/lib/services/openflare';

import { InstallCommand } from './install-command';
import { NodeSectionCard } from './node-detail-primitives';
import {
  NodeQuarantineDialog,
  NodeSecuritySection,
} from './node-security-section';
import { getErrorMessage } from './node-utils';

const nodesQueryKey = ['openflare', 'nodes'];

function NodeActionRow({
  title,
  description,
  children,
}: {
  title: string;
  description: string;
  children: ReactNode;
}) {
  return (
    <div className='flex flex-col items-start gap-3 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-center sm:justify-between'>
      <div className='flex min-w-0 flex-col gap-1'>
        <p className='text-sm font-medium'>{title}</p>
        <p className='text-xs text-muted-foreground'>{description}</p>
      </div>
      <div className='shrink-0'>{children}</div>
    </div>
  );
}

export function EdgeNodeSettingsTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const tc = useTranslations('common');
  const router = useRouter();
  const queryClient = useQueryClient();
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [quarantineOpen, setQuarantineOpen] = useState(false);
  const [unquarantineOpen, setUnquarantineOpen] = useState(false);
  const isQuarantined = node.status === 'quarantined';

  const forceSyncMutation = useMutation({
    mutationFn: () => NodeService.requestForceSync(node.id),
    onSuccess: async (updated) => {
      toast.success(t('edge.toastForceSync', { name: updated.name }));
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
    <div className='flex flex-col gap-6'>
      <NodeSecuritySection node={node} />

      <NodeSectionCard
        title={t('edge.runtimeMessages')}
        description={t('edge.runtimeMessagesDesc')}
      >
        <div className='flex flex-col gap-3'>
          {node.openresty_message ? (
            <p className='text-sm leading-6 wrap-anywhere whitespace-pre-wrap'>
              {node.openresty_message}
            </p>
          ) : (
            <p className='text-sm text-muted-foreground'>
              {t('edge.noExtraError')}
            </p>
          )}
          {node.restart_openresty_requested ? (
            <p className='flex items-start gap-2 text-sm text-warning'>
              <Activity className='size-4 shrink-0' />
              {t('edge.restartPending')}
            </p>
          ) : null}
        </div>
      </NodeSectionCard>

      {isQuarantined ? (
        <div className='rounded-md border border-dashed p-6 text-sm text-muted-foreground'>
          {t('security.quarantinedNoInstall')}
        </div>
      ) : (
        <InstallCommand node={node} />
      )}

      <Card
        className='border-destructive/30 bg-destructive/5'
        role='region'
        aria-labelledby='edge-node-actions'
      >
        <CardHeader className='pb-3'>
          <CardTitle className='text-base text-destructive'>
            <h2 id='edge-node-actions'>{t('edge.actionsTitle')}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className='divide-y divide-dashed divide-destructive/20'>
          <NodeActionRow
            title={t('forceSync')}
            description={t('edge.forceSyncHint')}
          >
            <Button
              variant='outline'
              size='sm'
              disabled={forceSyncMutation.isPending || isQuarantined}
              onClick={() => forceSyncMutation.mutate()}
            >
              <RotateCcw data-icon='inline-start' />
              {forceSyncMutation.isPending ? t('syncing') : t('forceSync')}
            </Button>
          </NodeActionRow>
          {isQuarantined ? (
            <NodeActionRow
              title={t('security.unquarantineAction')}
              description={t('edge.unquarantineHint')}
            >
              <Button
                variant='outline'
                size='sm'
                disabled={unquarantineMutation.isPending}
                onClick={() => setUnquarantineOpen(true)}
              >
                <ShieldCheck data-icon='inline-start' />
                {t('security.unquarantineAction')}
              </Button>
            </NodeActionRow>
          ) : (
            <NodeActionRow
              title={t('security.quarantineAction')}
              description={t('edge.quarantineHint')}
            >
              <Button
                variant='outline'
                size='sm'
                className='text-destructive hover:text-destructive'
                onClick={() => setQuarantineOpen(true)}
              >
                <ShieldAlert data-icon='inline-start' />
                {t('security.quarantineAction')}
              </Button>
            </NodeActionRow>
          )}
          <NodeActionRow title={t('delete')} description={t('edge.deleteHint')}>
            <Button
              variant='destructive'
              size='sm'
              onClick={() => setDeleteOpen(true)}
            >
              <Trash2 data-icon='inline-start' />
              {t('delete')}
            </Button>
          </NodeActionRow>
        </CardContent>
      </Card>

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
