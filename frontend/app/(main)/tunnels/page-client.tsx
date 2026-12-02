'use client';

import { useState } from 'react';
import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Loader2, Network, Plus, RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ConfirmDialog, PageContainer, PageHeader } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import type {
  TunnelDeployView,
  TunnelInput,
  TunnelView,
} from '@/lib/services/openflare';
import { TunnelService, tunnelQueryKey } from '@/lib/services/openflare';

import { DeployCommandDialog } from './components/deploy-command-dialog';
import { TopologyTab } from './components/topology-tab';
import { TunnelEditorDialog } from './components/tunnel-editor-dialog';
import { TunnelsTab } from './components/tunnels-tab';
import { getErrorMessage } from './components/tunnel-utils';

const VALID_TUNNEL_TABS = new Set(['tunnels', 'topology']);

export function TunnelsPageClient() {
  const t = useTranslations('tunnels');
  const tc = useTranslations('common');
  const router = useRouter();
  const pathname = usePathname();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();

  const tabParam = searchParams.get('tab');
  const activeTab =
    tabParam && VALID_TUNNEL_TABS.has(tabParam) ? tabParam : 'tunnels';

  const handleTabChange = (nextTab: string) => {
    const params = new URLSearchParams(searchParams.toString());
    if (nextTab === 'tunnels') {
      params.delete('tab');
    } else {
      params.set('tab', nextTab);
    }
    const query = params.toString();
    router.replace(query ? `${pathname}?${query}` : pathname, {
      scroll: false,
    });
  };
  const [tunnelDialogOpen, setTunnelDialogOpen] = useState(false);
  const [editingTunnel, setEditingTunnel] = useState<TunnelView | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<{
    id: number;
    name: string;
  } | null>(null);
  const [deployDialog, setDeployDialog] = useState<{
    title: string;
    accessToken: string;
    bootstrapToken: string;
    serverUrl: string;
    deployCommand: string;
  } | null>(null);

  const topologyQuery = useQuery({
    queryKey: [...tunnelQueryKey, 'topology'],
    queryFn: () => TunnelService.getTopology(),
    refetchInterval: (q) => (q.state.status === 'error' ? false : 15000),
    refetchIntervalInBackground: false,
  });

  const invalidateAll = async () => {
    await queryClient.invalidateQueries({ queryKey: tunnelQueryKey });
  };

  const saveTunnelMutation = useMutation<
    TunnelDeployView | TunnelView,
    Error,
    TunnelInput
  >({
    mutationFn: (payload: TunnelInput) =>
      editingTunnel
        ? TunnelService.updateTunnel(editingTunnel.id, payload)
        : TunnelService.createTunnel(payload),
    onSuccess: async (res) => {
      setTunnelDialogOpen(false);
      setEditingTunnel(null);
      await invalidateAll();
      if ('deploy_command' in res) {
        toast.success(t('tunnels.created'));
        setDeployDialog({
          title: t('deploy.tunnelTitle', { name: res.tunnel.name }),
          accessToken: res.access_token,
          bootstrapToken: res.bootstrap_token,
          serverUrl: res.server_url,
          deployCommand: res.deploy_command,
        });
      } else {
        toast.success(t('tunnels.updated'));
      }
    },
    onError: (err) =>
      toast.error(getErrorMessage(err, t('common.requestFailed'))),
  });

  const deleteMutation = useMutation({
    mutationFn: async () => {
      if (!deleteTarget) return;
      await TunnelService.deleteTunnel(deleteTarget.id);
    },
    onSuccess: async () => {
      toast.success(t('common.deleted'));
      setDeleteTarget(null);
      await invalidateAll();
    },
    onError: (err) =>
      toast.error(getErrorMessage(err, t('common.requestFailed'))),
  });

  const openTunnelDeploy = async (tunnel: TunnelView) => {
    try {
      const view = await TunnelService.getTunnelDeploy(tunnel.id);
      setDeployDialog({
        title: t('deploy.tunnelTitle', { name: tunnel.name }),
        accessToken: view.access_token,
        bootstrapToken: view.bootstrap_token,
        serverUrl: view.server_url,
        deployCommand: view.deploy_command,
      });
    } catch (err) {
      toast.error(getErrorMessage(err, t('common.requestFailed')));
    }
  };

  const topology = topologyQuery.data;
  const tunnels = topology?.tunnels ?? [];

  return (
    <PageContainer>
      <PageHeader
        icon={Network}
        title={t('title')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              className='h-7 text-xs'
              disabled={topologyQuery.isFetching}
              onClick={() => void invalidateAll()}
            >
              {topologyQuery.isFetching ? (
                <Loader2 className='size-3.5 mr-1 animate-spin' />
              ) : (
                <RefreshCw className='size-3.5 mr-1' />
              )}
              {t('common.refresh')}
            </Button>
            <Button
              variant='secondary'
              size='sm'
              className='h-7 text-xs'
              onClick={() => {
                setEditingTunnel(null);
                setTunnelDialogOpen(true);
              }}
            >
              <Plus className='size-3.5 mr-1' />
              {t('tunnels.create')}
            </Button>
          </>
        }
      />

      <Tabs
        value={activeTab}
        onValueChange={handleTabChange}
        className='w-full'
      >
        <TabsList>
          <TabsTrigger value='tunnels'>{t('tabs.tunnels')}</TabsTrigger>
          <TabsTrigger value='topology'>{t('tabs.topology')}</TabsTrigger>
        </TabsList>

        <TabsContent value='tunnels' className='mt-4'>
          <TunnelsTab
            tunnels={tunnels}
            onDeploy={(item) => void openTunnelDeploy(item)}
            onEdit={(item) => {
              setEditingTunnel(item);
              setTunnelDialogOpen(true);
            }}
            onDelete={(item) =>
              setDeleteTarget({
                id: item.id,
                name: item.name,
              })
            }
          />
        </TabsContent>

        <TabsContent value='topology' className='mt-4'>
          <TopologyTab topology={topology} />
        </TabsContent>
      </Tabs>

      <TunnelEditorDialog
        open={tunnelDialogOpen}
        tunnel={editingTunnel}
        submitting={saveTunnelMutation.isPending}
        onClose={() => {
          setTunnelDialogOpen(false);
          setEditingTunnel(null);
        }}
        onSubmit={async (payload) => {
          await saveTunnelMutation.mutateAsync(payload);
        }}
      />

      {deployDialog ? (
        <DeployCommandDialog
          open={Boolean(deployDialog)}
          title={deployDialog.title}
          accessToken={deployDialog.accessToken}
          bootstrapToken={deployDialog.bootstrapToken}
          serverUrl={deployDialog.serverUrl}
          deployCommand={deployDialog.deployCommand}
          onClose={() => setDeployDialog(null)}
        />
      ) : null}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(next) => !next && setDeleteTarget(null)}
        title={t('common.deleteTitle')}
        description={t('common.deleteDesc', { name: deleteTarget?.name ?? '' })}
        confirmLabel={
          deleteMutation.isPending
            ? t('common.deleting')
            : t('common.confirmDelete')
        }
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
      />
    </PageContainer>
  );
}
