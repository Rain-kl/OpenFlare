'use client';

import Link from 'next/link';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { Cpu, FileText, Plus, Server, Tags } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import type {
  NodeItem,
  NodeListQuery,
  NodeMutationPayload,
  NodeStatus,
  NodeType,
} from '@/lib/services/openflare';
import { NodeService } from '@/lib/services/openflare';

import { NodeEditorDialog } from './components/node-editor-dialog';
import { NodeTagsDialog } from './components/node-tags-dialog';
import { NodesTable, type NodeListView } from './components/nodes-table';
import {
  NodeListControls,
  NodePagination,
} from './components/node-list-controls';
import { getErrorMessage } from './components/node-utils';

const nodesQueryKey = ['openflare', 'nodes'];
const pageSize = 50;

export function NodesPageClient({
  nodeType = 'edge_node',
}: {
  nodeType?: NodeType;
} = {}) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const tc = useTranslations('common');
  const isCompute = nodeType === 'compute_node';
  const Icon = isCompute ? Cpu : Server;
  const createLabel = isCompute ? compute('createInstance') : t('create');
  const queryClient = useQueryClient();
  const [editingNode, setEditingNode] = useState<NodeItem | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [tagsOpen, setTagsOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<NodeItem | null>(null);
  const [page, setPage] = useState(1);
  const [view, setView] = useState<NodeListView>('list');
  const [search, setSearch] = useState('');
  const [debouncedSearch, setDebouncedSearch] = useState('');
  const [status, setStatus] = useState<NodeStatus | ''>('');
  const searchTooLong = new TextEncoder().encode(search.trim()).length > 256;

  const closeEditor = useCallback(() => {
    setEditingNode(null);
    setEditorOpen(false);
  }, []);

  const resetNodeActions = useCallback(() => {
    closeEditor();
    setDeleteTarget(null);
  }, [closeEditor]);

  const openEditor = (node: NodeItem | null = null) => {
    if (node && nodesQuery.isPlaceholderData) return;
    setEditingNode(node);
    setEditorOpen(true);
  };

  useEffect(() => {
    if (searchTooLong || search.trim() === debouncedSearch) return;
    const timeout = setTimeout(() => {
      setDebouncedSearch(search.trim());
      setPage(1);
      resetNodeActions();
    }, 300);
    return () => clearTimeout(timeout);
  }, [search, searchTooLong, debouncedSearch, resetNodeActions]);

  const query = {
    page,
    page_size: pageSize,
    search: debouncedSearch,
    status,
    node_type: nodeType,
    include_monitoring: true,
  };
  const nodesQuery = useQuery({
    queryKey: [...nodesQueryKey, 'page', query],
    queryFn: () => NodeService.listNodePage(query),
    placeholderData: (previousData, previousQuery) => {
      const previousParams = previousQuery?.queryKey[3] as
        | NodeListQuery
        | undefined;
      return previousParams?.search === query.search &&
        previousParams?.status === query.status &&
        previousParams?.node_type === query.node_type &&
        previousParams?.page_size === query.page_size
        ? previousData
        : undefined;
    },
    refetchInterval: (query) =>
      query.state.status === 'error' ? false : 15000,
    refetchIntervalInBackground: false,
  });

  const nodes = useMemo(
    () => nodesQuery.data?.results ?? [],
    [nodesQuery.data],
  );
  const total = nodesQuery.data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  if (
    !nodesQuery.isPlaceholderData &&
    nodesQuery.data?.page === page &&
    page > totalPages
  ) {
    setPage(totalPages);
    resetNodeActions();
  }

  const saveMutation = useMutation({
    mutationFn: ({
      id,
      payload,
    }: {
      id?: number;
      payload: NodeMutationPayload;
    }) =>
      id !== undefined
        ? NodeService.updateNode(id, payload)
        : NodeService.createNode(payload),
    onSuccess: async (_data, variables) => {
      toast.success(variables.id !== undefined ? t('updated') : t('created'));
      closeEditor();
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('requestFailed')));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: number) => NodeService.deleteNode(id),
    onSuccess: async () => {
      toast.success(t('deleted'));
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: nodesQueryKey });
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('requestFailed')));
    },
  });

  const handleRefresh = () => {
    void queryClient.invalidateQueries({ queryKey: nodesQueryKey });
  };

  return (
    <PageContainer>
      <PageHeader
        icon={Icon}
        title={isCompute ? compute('instanceManagement') : t('title')}
        actions={
          <>
            {!isCompute && (
              <>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() => setTagsOpen(true)}
                >
                  <Tags data-icon='inline-start' />
                  {t('manageTags')}
                </Button>
                <Button variant='outline' size='icon-sm' asChild>
                  <Link
                    href='/apply-logs'
                    aria-label={t('applyLogs')}
                    title={t('applyLogs')}
                  >
                    <FileText />
                  </Link>
                </Button>
              </>
            )}
            <Button
              type='button'
              variant='secondary'
              size='icon-sm'
              aria-label={createLabel}
              title={createLabel}
              onClick={() => openEditor()}
            >
              <Plus />
            </Button>
          </>
        }
      />

      <Card className='gap-2'>
        <CardHeader className='flex flex-wrap items-start justify-between gap-3 px-4'>
          <CardTitle className='flex min-h-8 items-center text-base font-semibold'>
            {isCompute ? compute('instanceList') : t('listTitle')}
          </CardTitle>
          <NodeListControls
            view={view}
            onViewChange={setView}
            search={search}
            searchTooLong={searchTooLong}
            onSearchChange={setSearch}
            status={status}
            onStatusChange={(value) => {
              setStatus(value);
              setPage(1);
              resetNodeActions();
            }}
            refreshing={nodesQuery.isFetching}
            onRefresh={handleRefresh}
          />
        </CardHeader>
        <CardContent className='flex flex-col gap-3 px-4'>
          {nodes.some((item) => item.owner_user_id === '0') && (
            <Alert className='border-dashed'>
              <AlertDescription>{t('unownedNotice')}</AlertDescription>
            </Alert>
          )}
          {nodesQuery.data?.monitoring_unavailable && (
            <Alert>
              <AlertDescription>{t('monitoring.unavailable')}</AlertDescription>
            </Alert>
          )}
          {nodesQuery.isLoading ? (
            <LoadingStateWithBorder
              icon={Icon}
              description={t('loadingList')}
            />
          ) : nodesQuery.isError ? (
            <div className='p-8 border border-dashed rounded-lg'>
              <ErrorInline
                message={getErrorMessage(nodesQuery.error, t('requestFailed'))}
                onRetry={handleRefresh}
                className='justify-center'
              />
            </div>
          ) : nodes.length === 0 ? (
            <EmptyStateWithBorder
              icon={Icon}
              description={
                debouncedSearch || status
                  ? t('emptyFilter')
                  : isCompute
                    ? compute('emptyInstances')
                    : t('emptyAll')
              }
            />
          ) : (
            <NodesTable
              nodes={nodes}
              view={view}
              deletingId={
                deleteMutation.isPending ? (deleteTarget?.id ?? null) : null
              }
              onEdit={openEditor}
              onDelete={(node) => {
                if (!nodesQuery.isPlaceholderData) setDeleteTarget(node);
              }}
              actionsDisabled={nodesQuery.isPlaceholderData}
            />
          )}
          {nodesQuery.data && (
            <NodePagination
              page={nodesQuery.data.page}
              total={total}
              totalPages={totalPages}
              loading={nodesQuery.isFetching || nodesQuery.isPlaceholderData}
              onPageChange={(value) => {
                setPage(value);
                resetNodeActions();
              }}
            />
          )}
        </CardContent>
      </Card>

      <NodeEditorDialog
        open={editorOpen}
        node={editingNode}
        nodeType={nodeType}
        submitting={
          saveMutation.isPending ||
          (Boolean(editingNode) && nodesQuery.isPlaceholderData)
        }
        onClose={closeEditor}
        onSubmit={async (payload) => {
          if (editingNode && nodesQuery.isPlaceholderData) return;
          try {
            await saveMutation.mutateAsync({
              id: editingNode?.id,
              payload,
            });
          } catch {
            // saveMutation.onError surfaces the error toast and keeps the dialog open.
          }
        }}
      />

      {!isCompute && (
        <NodeTagsDialog open={tagsOpen} onOpenChange={setTagsOpen} />
      )}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: deleteTarget?.name ?? '' })}
        confirmLabel={
          deleteMutation.isPending ? t('deleting') : t('confirmDelete')
        }
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        disabled={nodesQuery.isPlaceholderData}
        onConfirm={() => {
          if (deleteTarget && !nodesQuery.isPlaceholderData) {
            deleteMutation.mutate(deleteTarget.id);
          }
        }}
      />
    </PageContainer>
  );
}
