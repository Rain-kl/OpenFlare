'use client';

import Link from 'next/link';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useRouter, useSearchParams } from 'next/navigation';
import { ArrowLeft, MapPin, Trash2 } from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  Sensitive,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { OriginService } from '@/lib/services/openflare';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

import { useTranslations } from 'next-intl';

import { OriginEditorDialog } from '../components/origin-editor-dialog';

export function OriginDetailPageClient() {
  const t = useTranslations('origins');
  const tc = useTranslations('common');
  const router = useRouter();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const originId = searchParams.get('id')?.trim() ?? '';
  const parsedId = Number(originId);
  const enabled = originId !== '' && Number.isFinite(parsedId);

  const [editorOpen, setEditorOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);

  const originQuery = useQuery({
    queryKey: ['openflare', 'origins', originId],
    queryFn: () => OriginService.getById(parsedId),
    enabled,
  });

  const deleteMutation = useMutation({
    mutationFn: () => OriginService.deleteById(parsedId),
    onSuccess: async () => {
      toast.success(t('deleted'));
      await queryClient.invalidateQueries({
        queryKey: ['openflare', 'origins'],
      });
      router.replace('/origins');
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('deleteFailed')));
    },
  });

  const origin = originQuery.data;

  if (!enabled) {
    return (
      <PageContainer>
        <EmptyStateWithBorder description={t('missingId')} />
      </PageContainer>
    );
  }

  if (originQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={MapPin}
          description={t('loadingDetail')}
        />
      </PageContainer>
    );
  }

  if (originQuery.isError) {
    return (
      <PageContainer>
        <ErrorInline
          message={getErrorMessage(originQuery.error, t('loadFailed'))}
          onRetry={() => void originQuery.refetch()}
        />
      </PageContainer>
    );
  }

  if (!origin) {
    return (
      <PageContainer className='gap-4'>
        <Button variant='ghost' size='sm' className='w-fit' asChild>
          <Link href='/origins'>
            <ArrowLeft className='size-4 mr-1' />
            {t('backToList')}
          </Link>
        </Button>
        <EmptyStateWithBorder description={t('notFound')} />
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <div className='space-y-3'>
        <Button variant='ghost' size='sm' className='h-8 px-2 -ml-2' asChild>
          <Link href='/origins'>
            <ArrowLeft className='size-4 mr-1' />
            {t('backToList')}
          </Link>
        </Button>
        <PageHeader
          icon={MapPin}
          title={origin.name}
          description={
            <Sensitive className='font-mono tabular-nums'>
              {origin.address}
            </Sensitive>
          }
          actions={
            <>
              <Button
                variant='outline'
                size='sm'
                onClick={() => setEditorOpen(true)}
              >
                {t('editOrigin')}
              </Button>
              <Button
                variant='destructive'
                size='sm'
                onClick={() => setDeleteOpen(true)}
              >
                <Trash2 className='size-3.5 mr-1' />
                {t('deleteOrigin')}
              </Button>
            </>
          }
        />
      </div>

      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        <div className='rounded-lg border border-dashed px-4 py-3'>
          <p className='text-[10px] uppercase tracking-wider text-muted-foreground'>
            {t('boundRoutes')}
          </p>
          <Badge variant='outline' className='mt-2 text-[10px]'>
            {t('routeCount', { count: origin.route_count })}
          </Badge>
        </div>
        <div className='rounded-lg border border-dashed px-4 py-3'>
          <p className='text-[10px] uppercase tracking-wider text-muted-foreground'>
            {t('createdAt')}
          </p>
          <p className='mt-2 text-sm'>{formatDateTime(origin.created_at)}</p>
        </div>
        <div className='rounded-lg border border-dashed px-4 py-3'>
          <p className='text-[10px] uppercase tracking-wider text-muted-foreground'>
            {t('updatedAt')}
          </p>
          <p className='mt-2 text-sm'>{formatDateTime(origin.updated_at)}</p>
        </div>
        <div className='rounded-lg border border-dashed px-4 py-3 sm:col-span-2 xl:col-span-1'>
          <p className='text-[10px] uppercase tracking-wider text-muted-foreground'>
            {t('remark')}
          </p>
          <p className='mt-2 text-sm text-muted-foreground'>
            {origin.remark || t('noRemark')}
          </p>
        </div>
      </div>

      <div className='border border-dashed rounded-lg overflow-hidden bg-background'>
        <div className='px-4 py-3 border-b border-dashed'>
          <h2 className='text-sm font-semibold'>{t('relatedRoutes')}</h2>
          <p className='text-xs text-muted-foreground mt-1'>
            {t('relatedRoutesDesc')}
          </p>
        </div>
        {origin.routes.length === 0 ? (
          <EmptyStateWithBorder
            title={t('noRelatedRoutes')}
            description={t('noRelatedRoutesDesc')}
          />
        ) : (
          <Table>
            <TableHeader className='bg-muted/40'>
              <TableRow className='border-dashed hover:bg-transparent'>
                <TableHead className='text-xs font-semibold'>
                  {t('domain')}
                </TableHead>
                <TableHead className='text-xs font-semibold'>
                  {t('address')}
                </TableHead>
                <TableHead className='text-xs font-semibold'>
                  {t('status')}
                </TableHead>
                <TableHead className='text-xs font-semibold'>
                  {t('updatedAt')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {origin.routes.map((route) => (
                <TableRow key={route.id} className='border-dashed'>
                  <TableCell className='text-xs font-medium'>
                    {route.domain}
                  </TableCell>
                  <TableCell className='text-xs text-muted-foreground'>
                    <Sensitive className='font-mono'>
                      {route.origin_url}
                    </Sensitive>
                  </TableCell>
                  <TableCell>
                    <Badge variant='outline' className='text-[10px]'>
                      {route.enabled ? t('enabled') : t('disabled')}
                    </Badge>
                  </TableCell>
                  <TableCell className='text-xs text-muted-foreground'>
                    {formatDateTime(route.updated_at)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>

      <OriginEditorDialog
        open={editorOpen}
        onOpenChange={setEditorOpen}
        origin={origin}
        onSaved={() => void originQuery.refetch()}
      />

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: origin.name })}
        confirmLabel={t('confirmDelete')}
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
      />
    </PageContainer>
  );
}
