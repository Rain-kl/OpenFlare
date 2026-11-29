'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRight, Link2, Loader2, Unlink } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { persistRedirectTarget } from '@/components/auth/auth-form-utils';
import { EmptyStateWithBorder } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Separator } from '@/components/ui/separator';
import { AuthService } from '@/lib/services/auth';

export function ExternalAccountsCard() {
  const t = useTranslations('settings.profile');
  const queryClient = useQueryClient();

  const externalAccountBindingsQuery = useQuery({
    queryKey: ['auth', 'external-accounts'],
    queryFn: () => AuthService.getExternalAccountBindings(),
  });

  const publicAuthSourcesQuery = useQuery({
    queryKey: ['auth', 'public-sources'],
    queryFn: () => AuthService.getAuthSources(),
  });

  const bindSourceMutation = useMutation({
    mutationFn: async (sourceName: string) => {
      const { authorize_url } = await AuthService.getAuthorizeUrl(
        sourceName,
        'bind',
      );
      if (typeof window !== 'undefined') {
        persistRedirectTarget(
          `${window.location.pathname}${window.location.search}`,
        );
        window.location.href = authorize_url;
      }
    },
    onError: (error: Error) => {
      toast.error(error.message || t('bindSourceFailed'));
    },
  });

  const unbindSourceMutation = useMutation({
    mutationFn: (id: string) => AuthService.deleteExternalAccountBinding(id),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: ['auth', 'external-accounts'],
      });
      toast.success(t('bindingRemoved'));
    },
    onError: (error: Error) => {
      toast.error(error.message || t('bindSourceFailed'));
    },
  });

  return (
    <div className='flex flex-col justify-between space-y-6 rounded-lg border border-dashed bg-card p-6'>
      <div>
        <div className='flex items-center gap-2 border-b border-dashed pb-4'>
          <div className='rounded-lg bg-primary/10 p-1.5 text-primary'>
            <Link2 className='size-4' />
          </div>
          <div>
            <h2 className='text-base font-semibold tracking-tight'>
              {t('thirdPartyBinding')}
            </h2>
            <p className='text-[11px] text-muted-foreground'>
              {t('thirdPartyBindingDesc')}
            </p>
          </div>
        </div>

        <div className='space-y-2 pt-4'>
          <h3 className='text-[11px] font-semibold uppercase tracking-wider text-muted-foreground'>
            {t('boundAccounts')}
          </h3>
          {externalAccountBindingsQuery.isPending ? (
            <div className='flex items-center justify-center py-4'>
              <Loader2 className='size-4 animate-spin text-primary' />
            </div>
          ) : (externalAccountBindingsQuery.data ?? []).length > 0 ? (
            <div className='space-y-2'>
              {(externalAccountBindingsQuery.data ?? []).map((binding) => (
                <div
                  key={binding.id}
                  className='flex items-center justify-between gap-4 rounded-xl border border-dashed bg-card p-3 transition-colors hover:bg-muted/10'
                >
                  <div className='space-y-0.5'>
                    <span className='block text-xs font-semibold text-foreground'>
                      {binding.auth_source_label}
                    </span>
                    <span className='block max-w-[150px] truncate font-mono text-[10px] text-muted-foreground'>
                      {binding.external_username ||
                        binding.email ||
                        t('noAccountIdentifier')}
                    </span>
                  </div>
                  <Button
                    type='button'
                    variant='ghost'
                    size='sm'
                    disabled={unbindSourceMutation.isPending}
                    className='h-7 rounded-lg px-2 text-[11px] text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive'
                    onClick={() => unbindSourceMutation.mutate(binding.id)}
                  >
                    <Unlink className='mr-1 size-3' />
                    {t('unbind')}
                  </Button>
                </div>
              ))}
            </div>
          ) : (
            <EmptyStateWithBorder
              icon={Link2}
              title={t('noBoundAccounts')}
              description=''
              iconSize='sm'
              className='py-6'
            />
          )}
        </div>

        <Separator className='my-4 border-dashed' />

        <div className='space-y-2'>
          <h3 className='text-[11px] font-semibold uppercase tracking-wider text-muted-foreground'>
            {t('bindNewAccount')}
          </h3>
          {publicAuthSourcesQuery.isPending ? (
            <div className='flex items-center justify-center py-4'>
              <Loader2 className='size-4 animate-spin text-primary' />
            </div>
          ) : (publicAuthSourcesQuery.data ?? []).length > 0 ? (
            <div className='grid grid-cols-1 gap-2'>
              {(publicAuthSourcesQuery.data ?? []).map((source) => (
                <Button
                  key={source.id}
                  type='button'
                  variant='dashed'
                  disabled={bindSourceMutation.isPending}
                  className='group flex h-8 w-full items-center justify-between rounded-xl px-3 py-2 text-left text-xs font-normal transition-colors hover:border-primary/30 hover:bg-primary/5 hover:text-primary'
                  onClick={() => bindSourceMutation.mutate(source.name)}
                >
                  <div className='flex items-center gap-1.5'>
                    <Link2 className='size-3 text-muted-foreground group-hover:text-primary' />
                    <span>
                      {t('bindSource', {
                        name: source.display_name || source.name,
                      })}
                    </span>
                  </div>
                  <ArrowRight className='size-3 -translate-x-1 text-primary opacity-0 transition-all group-hover:translate-x-0 group-hover:opacity-100' />
                </Button>
              ))}
            </div>
          ) : (
            <div className='py-2 text-center text-[11px] text-muted-foreground'>
              {t('noAvailableSources')}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
