'use client';

import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Eye, MapPin, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  Sensitive,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { type OriginItem, OriginService } from '@/lib/services/openflare';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

import { useTranslations } from 'next-intl';

import { OriginEditorDialog } from './components/origin-editor-dialog';

const originsQueryKey = ['openflare', 'origins'] as const;

export default function OriginsPage() {
  const t = useTranslations('origins');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingOrigin, setEditingOrigin] = useState<OriginItem | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<OriginItem | null>(null);

  const originsQuery = useQuery({
    queryKey: originsQueryKey,
    queryFn: () => OriginService.list(),
  });

  const origins = useMemo(() => originsQuery.data ?? [], [originsQuery.data]);

  const deleteMutation = useMutation({
    mutationFn: (id: number) => OriginService.deleteById(id),
    onSuccess: async () => {
      toast.success(t('deleted'));
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: originsQueryKey });
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('deleteFailed')));
    },
  });

  return (
    <PageContainer>
      <PageHeader
        icon={MapPin}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => void originsQuery.refetch()}
              disabled={originsQuery.isFetching}
            >
              <RefreshCw
                className={`size-3.5 mr-1 ${originsQuery.isFetching ? 'animate-spin' : ''}`}
              />
              {t('refresh')}
            </Button>
            <Button
              size='sm'
              onClick={() => {
                setEditingOrigin(null);
                setEditorOpen(true);
              }}
            >
              <Plus className='size-3.5 mr-1' />
              {t('create')}
            </Button>
          </>
        }
      />

      {originsQuery.isError ? (
        <ErrorInline
          message={getErrorMessage(originsQuery.error, t('loadFailed'))}
          onRetry={() => void originsQuery.refetch()}
        />
      ) : null}

      <div className='border border-dashed rounded-lg overflow-hidden bg-background'>
        {originsQuery.isLoading ? (
          <LoadingStateWithBorder />
        ) : origins.length === 0 ? (
          <EmptyStateWithBorder
            title={t('emptyTitle')}
            description={t('emptyDesc')}
          />
        ) : (
          <div className='grid gap-0 md:grid-cols-2'>
            {origins.map((origin) => (
              <article
                key={origin.id}
                className='border-b border-dashed p-4 md:[&:nth-child(odd)]:border-r'
              >
                <div className='flex items-start justify-between gap-4'>
                  <div className='min-w-0 space-y-2'>
                    <div className='flex flex-wrap items-center gap-2'>
                      <h2 className='text-base font-semibold'>{origin.name}</h2>
                      <StatusBadge
                        tone={origin.route_count > 0 ? 'success' : 'warning'}
                        className='text-[10px]'
                      >
                        {t('routeCount', { count: origin.route_count })}
                      </StatusBadge>
                    </div>
                    <p className='text-sm'>
                      <Sensitive className='font-mono tabular-nums'>
                        {origin.address}
                      </Sensitive>
                    </p>
                    <p className='text-sm text-muted-foreground'>
                      {origin.remark || t('noRemark')}
                    </p>
                    <p className='text-xs text-muted-foreground'>
                      {t('lastUpdated', {
                        date: formatDateTime(origin.updated_at),
                      })}
                    </p>
                  </div>
                  <ListActions align='end' className='shrink-0'>
                    <ListActionButton
                      icon={Eye}
                      label={t('detail')}
                      href={`/origins/detail?id=${origin.id}`}
                    />
                    <ListActionButton
                      icon={Pencil}
                      label={t('edit')}
                      onClick={() => {
                        setEditingOrigin(origin);
                        setEditorOpen(true);
                      }}
                    />
                    <ListActionButton
                      icon={Trash2}
                      label={tc('delete')}
                      tone='destructive'
                      onClick={() => setDeleteTarget(origin)}
                    />
                  </ListActions>
                </div>
              </article>
            ))}
          </div>
        )}
      </div>

      <OriginEditorDialog
        open={editorOpen}
        onOpenChange={setEditorOpen}
        origin={editingOrigin}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: deleteTarget?.name ?? '' })}
        confirmLabel={t('confirmDelete')}
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </PageContainer>
  );
}
