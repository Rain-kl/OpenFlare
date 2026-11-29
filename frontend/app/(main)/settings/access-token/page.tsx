'use client';

import * as React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  Key,
  Loader2,
  Plus,
  RefreshCw,
  Shield,
  Trash2,
} from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ListActionButton,
  ListActions,
  PageContainer,
} from '@/components/common';
import { useAuth } from '@/components/providers/auth-provider';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import type { AppLocale } from '@/i18n/config';
import { formatDateTime } from '@/i18n/format';
import type { CreateTokenResponse } from '@/lib/services/user';
import { UserService } from '@/lib/services/user';
import { SettingsSubpageHeader } from '../components/settings-subpage-header';
import { CreateTokenDialog, ViewTokenDialog } from './components/token-dialogs';

type ConfirmTarget = { id: number; name: string };

export default function AccessTokenPage() {
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const tCommon = useTranslations('common');
  const ta = useTranslations('settings.accessToken');
  const locale = useLocale() as AppLocale;

  const [createDialogOpen, setCreateDialogOpen] = React.useState(false);
  const [newCreatedToken, setNewCreatedToken] =
    React.useState<CreateTokenResponse | null>(null);
  const [deleteTarget, setDeleteTarget] = React.useState<ConfirmTarget | null>(
    null,
  );
  const [rotateTarget, setRotateTarget] = React.useState<ConfirmTarget | null>(
    null,
  );

  const accessTokensQuery = useQuery({
    queryKey: ['user', 'access-tokens'],
    queryFn: () => UserService.getAccessTokens(),
  });

  const createTokenMutation = useMutation({
    mutationFn: ({ name, isAdmin }: { name: string; isAdmin: boolean }) =>
      UserService.createAccessToken(name, isAdmin),
    onSuccess: (data) => {
      setNewCreatedToken(data);
      setCreateDialogOpen(false);
      void queryClient.invalidateQueries({
        queryKey: ['user', 'access-tokens'],
      });
      toast.success(ta('createSuccess'));
    },
    onError: (error: Error) => {
      toast.error(error.message || ta('createFailed'));
    },
  });

  const deleteTokenMutation = useMutation({
    mutationFn: (id: number) => UserService.deleteAccessToken(id),
    onSuccess: () => {
      setDeleteTarget(null);
      void queryClient.invalidateQueries({
        queryKey: ['user', 'access-tokens'],
      });
      toast.success(ta('deleteSuccess'));
    },
    onError: (error: Error) => {
      toast.error(error.message || ta('deleteFailed'));
    },
  });

  const rotateTokenMutation = useMutation({
    mutationFn: (id: number) => UserService.rotateAccessToken(id),
    onSuccess: (data) => {
      setRotateTarget(null);
      setNewCreatedToken(data);
      void queryClient.invalidateQueries({
        queryKey: ['user', 'access-tokens'],
      });
      toast.success(ta('rotateSuccess'));
    },
    onError: (error: Error) => {
      toast.error(error.message || ta('rotateFailed'));
    },
  });

  return (
    <PageContainer className='space-y-6'>
      <SettingsSubpageHeader
        breadcrumb={ta('breadcrumb')}
        title={ta('title')}
        description={ta('subtitle')}
        actions={
          <Button
            type='button'
            onClick={() => setCreateDialogOpen(true)}
            variant='secondary'
          >
            <Plus className='mr-1.5 size-4' />
            {ta('generate')}
          </Button>
        }
      />

      <div className='flex gap-3 rounded-xl border border-dashed border-warning/30 bg-warning/5 p-4 text-xs leading-relaxed text-warning'>
        <AlertTriangle className='mt-0.5 size-4 shrink-0' />
        <div className='space-y-1'>
          <span className='font-bold'>{ta('securityTitle')}</span>
          <p className='text-muted-foreground'>{ta('securityBody')}</p>
        </div>
      </div>

      <Card>
        <CardHeader className='border-b border-dashed pb-4'>
          <CardTitle className='text-base font-semibold'>
            {ta('listTitle')}
          </CardTitle>
          <CardDescription className='text-xs'>
            {ta('listDesc')}
          </CardDescription>
        </CardHeader>
        <CardContent className='space-y-4 pt-6'>
          {accessTokensQuery.isPending ? (
            <div className='flex items-center justify-center py-8'>
              <Loader2 className='size-6 animate-spin text-primary' />
            </div>
          ) : (accessTokensQuery.data ?? []).length > 0 ? (
            <div className='space-y-3'>
              {(accessTokensQuery.data ?? []).map((token) => (
                <div
                  key={token.id}
                  className='flex flex-col justify-between gap-4 rounded-xl border border-dashed bg-card p-4 transition-colors hover:bg-muted/10 sm:flex-row sm:items-center'
                >
                  <div className='space-y-1'>
                    <div className='flex items-center gap-2'>
                      <span className='text-sm font-semibold text-foreground'>
                        {token.name}
                      </span>
                      {token.is_admin ? (
                        <Badge
                          variant='destructive'
                          className='h-4 px-1.5 py-0 text-[10px] font-semibold'
                        >
                          <Shield className='mr-0.5 size-2.5' />
                          {ta('adminBadge')}
                        </Badge>
                      ) : (
                        <Badge
                          variant='neutral'
                          className='h-4 px-1.5 py-0 text-[10px] font-semibold'
                        >
                          {ta('userToken')}
                        </Badge>
                      )}
                    </div>
                    <div className='flex flex-col gap-1 text-xs text-muted-foreground'>
                      <div className='w-fit select-all rounded border border-dashed bg-muted/30 px-2 py-0.5 font-mono'>
                        {token.masked_token}
                      </div>
                      <div className='flex flex-wrap gap-x-4 gap-y-0.5 pt-1'>
                        <span>
                          {ta('createdAt', {
                            date: token.created_at
                              ? formatDateTime(token.created_at, locale)
                              : '—',
                          })}
                        </span>
                      </div>
                    </div>
                  </div>
                  <ListActions align='end' className='shrink-0 sm:self-center'>
                    <ListActionButton
                      icon={RefreshCw}
                      label={ta('rotate')}
                      tone='primary'
                      disabled={rotateTokenMutation.isPending}
                      loading={
                        rotateTokenMutation.isPending &&
                        rotateTokenMutation.variables === token.id
                      }
                      onClick={() =>
                        setRotateTarget({ id: token.id, name: token.name })
                      }
                    />
                    <ListActionButton
                      icon={Trash2}
                      label={ta('revoke')}
                      tone='destructive'
                      disabled={deleteTokenMutation.isPending}
                      onClick={() =>
                        setDeleteTarget({ id: token.id, name: token.name })
                      }
                    />
                  </ListActions>
                </div>
              ))}
            </div>
          ) : (
            <EmptyStateWithBorder
              icon={Key}
              title={ta('empty')}
              className='py-10'
              action={
                <Button
                  type='button'
                  variant='dashed'
                  size='sm'
                  onClick={() => setCreateDialogOpen(true)}
                >
                  <Plus className='mr-1 size-3.5' />
                  {ta('generateFirst')}
                </Button>
              }
            />
          )}
        </CardContent>
      </Card>

      <CreateTokenDialog
        open={createDialogOpen}
        onOpenChange={setCreateDialogOpen}
        isAdmin={Boolean(user?.is_admin)}
        isPending={createTokenMutation.isPending}
        onSubmit={(payload) => createTokenMutation.mutate(payload)}
      />

      <ViewTokenDialog
        token={newCreatedToken}
        onClose={() => setNewCreatedToken(null)}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={ta('deleteConfirmTitle')}
        description={ta('deleteConfirm', { name: deleteTarget?.name ?? '' })}
        cancelLabel={tCommon('cancel')}
        confirmLabel={
          deleteTokenMutation.isPending ? ta('revoking') : ta('confirmRevoke')
        }
        tone='destructive'
        loading={deleteTokenMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteTokenMutation.mutate(deleteTarget.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(rotateTarget)}
        onOpenChange={(open) => !open && setRotateTarget(null)}
        title={ta('rotateConfirmTitle')}
        description={ta('rotateConfirm', { name: rotateTarget?.name ?? '' })}
        cancelLabel={tCommon('cancel')}
        confirmLabel={
          rotateTokenMutation.isPending ? ta('rotating') : ta('confirmRotate')
        }
        tone='default'
        loading={rotateTokenMutation.isPending}
        onConfirm={() => {
          if (rotateTarget) rotateTokenMutation.mutate(rotateTarget.id);
        }}
      />
    </PageContainer>
  );
}
