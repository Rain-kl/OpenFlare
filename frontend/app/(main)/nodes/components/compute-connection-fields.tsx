import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import type { UseFormReturn } from 'react-hook-form';

import { EmptyInline, ErrorInline } from '@/components/common';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { TunnelService, tunnelQueryKey } from '@/lib/services/openflare';

import type { NodeFormValues } from './node-editor-dialog';

const modes = ['local_unix', 'direct', 'relay'] as const;

export function ComputeConnectionFields({
  form,
  open,
  legacy,
}: {
  form: UseFormReturn<NodeFormValues>;
  open: boolean;
  legacy: boolean;
}) {
  const t = useTranslations('compute');
  const mode = form.watch('compute_connection_mode');
  const poolID = form.watch('compute_relay_pool_id');
  const directURL = form.watch('compute_direct_url');
  const pools = useQuery({
    queryKey: [...tunnelQueryKey, 'pools'],
    queryFn: () => TunnelService.listPools(),
    enabled: open && mode === 'relay',
  });
  const error = form.formState.errors.compute_relay_pool_id?.message;

  return (
    <>
      <div className='space-y-2'>
        <Label htmlFor='compute-connection-mode'>{t('connectionMode')}</Label>
        <Select
          value={mode}
          onValueChange={(value) => {
            if (!value) return;
            form.setValue('compute_connection_mode', value as typeof mode, {
              shouldDirty: true,
            });
          }}
        >
          <SelectTrigger id='compute-connection-mode' className='w-full'>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {legacy && (
              <SelectItem value='auto'>{t('connectionModes.auto')}</SelectItem>
            )}
            {modes.map((item) => (
              <SelectItem key={item} value={item}>
                {t(`connectionModes.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {mode === 'local_unix' && (
          <p className='text-xs text-muted-foreground'>{t('localEdgeHint')}</p>
        )}
      </div>
      {mode === 'direct' && (
        <div className='space-y-2'>
          <Label htmlFor='compute-direct-url'>{t('directEndpoint')}</Label>
          <Input
            id='compute-direct-url'
            type='url'
            maxLength={512}
            placeholder='https://compute.example.com:8443'
            aria-describedby='compute-direct-description'
            {...form.register('compute_direct_url')}
          />
          <p
            id='compute-direct-description'
            className='text-xs text-muted-foreground'
          >
            {t('directEndpointHint')}
          </p>
          {directURL.trim().toLowerCase().startsWith('http://') && (
            <p className='text-xs text-warning'>
              {t('directEndpointHttpWarning')}
            </p>
          )}
        </div>
      )}
      {mode === 'relay' && (
        <div className='space-y-2'>
          <Label htmlFor='compute-relay-pool'>{t('relayPool')}</Label>
          <Select
            value={poolID}
            onValueChange={(value) => {
              if (!value) return;
              form.setValue('compute_relay_pool_id', value, {
                shouldDirty: true,
                shouldValidate: true,
              });
            }}
            disabled={!pools.data?.length}
          >
            <SelectTrigger
              id='compute-relay-pool'
              className='w-full'
              aria-invalid={!!error}
              aria-describedby={error ? 'compute-relay-pool-error' : undefined}
            >
              <SelectValue
                placeholder={t(
                  pools.isPending ? 'relayPoolsLoading' : 'selectRelayPool',
                )}
              />
            </SelectTrigger>
            <SelectContent>
              {pools.data?.map((pool) => (
                <SelectItem key={pool.id} value={String(pool.id)}>
                  {pool.name} ({pool.pool_key})
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {pools.isError && (
            <ErrorInline
              message={t('relayPoolsLoadFailed')}
              onRetry={() => void pools.refetch()}
            />
          )}
          {pools.isSuccess && !pools.data.length && (
            <EmptyInline message={t('noRelayPools')} className='py-2' />
          )}
          {error && (
            <p
              id='compute-relay-pool-error'
              className='text-xs text-destructive'
            >
              {error}
            </p>
          )}
        </div>
      )}
    </>
  );
}
