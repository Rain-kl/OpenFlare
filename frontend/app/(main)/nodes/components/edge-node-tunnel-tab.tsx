'use client';

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { SlidersHorizontal } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import { ErrorInline, StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  type NodeItem,
  NodeService,
  tunnelQueryKey,
} from '@/lib/services/openflare';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

import { EdgeNodeTunnelObservations } from './edge-node-tunnel-observations';
import { defaultTunnelIngressPort, isMeaningfulTime } from './node-utils';

export function EdgeNodeTunnelTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes.edge.tunnel');
  const common = useTranslations('common');
  const queryClient = useQueryClient();
  const configured = node.tunnel_ingress_port ?? 0;
  const listening =
    node.status === 'online' &&
    configured > 0 &&
    node.tunnel_ingress_live_port === configured;

  const [draft, setDraft] = useState<{ enabled: boolean; port: string } | null>(
    null,
  );
  const settings = draft ?? {
    enabled: configured > 0,
    port: String(configured || defaultTunnelIngressPort),
  };
  const port = settings.enabled ? Number(settings.port) : 0;
  const invalid =
    settings.enabled &&
    (!/^\d+$/.test(settings.port) || port < 1 || port > 65535);
  const changed = !invalid && port !== configured;
  const save = useMutation({
    mutationFn: (port: number) =>
      NodeService.setTunnelIngressPort(node.id, port),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] }),
        queryClient.invalidateQueries({ queryKey: tunnelQueryKey }),
      ]);
      setDraft(null);
    },
  });

  let status:
    | 'disabled'
    | 'waiting'
    | 'listening'
    | 'pending'
    | 'offline'
    | 'quarantined' = 'waiting';
  if (configured === 0) status = 'disabled';
  else if (listening) status = 'listening';
  else if (node.status !== 'online') status = node.status;

  return (
    <div className='space-y-6'>
      <section aria-labelledby='edge-tunnel-status' className='space-y-3'>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <h2 id='edge-tunnel-status' className='text-base font-semibold'>
            {t('title')}
          </h2>
          <Dialog
            open={draft !== null}
            onOpenChange={(open) => {
              if (save.isPending) return;
              save.reset();
              setDraft(open ? settings : null);
            }}
          >
            <DialogTrigger asChild>
              <Button variant='outline' size='sm'>
                <SlidersHorizontal aria-hidden='true' className='size-4' />
                {t('settingsTitle')}
              </Button>
            </DialogTrigger>
            <DialogContent
              className='sm:max-w-sm md:max-w-sm'
              showCloseButton={false}
            >
              <DialogHeader>
                <DialogTitle>{t('settingsTitle')}</DialogTitle>
                <DialogDescription>
                  {t('settingsTarget', { name: node.name })}
                </DialogDescription>
              </DialogHeader>
              <form
                className='space-y-4'
                onSubmit={(event) => {
                  event.preventDefault();
                  if (changed && !save.isPending) save.mutate(port);
                }}
              >
                <div className='flex min-h-8 items-center gap-2'>
                  <Checkbox
                    id='edge-tunnel-enabled'
                    checked={settings.enabled}
                    disabled={save.isPending}
                    onCheckedChange={(checked) =>
                      setDraft({ ...settings, enabled: checked === true })
                    }
                  />
                  <Label htmlFor='edge-tunnel-enabled'>
                    {t('enableIngress')}
                  </Label>
                </div>
                {settings.enabled && (
                  <div className='space-y-2'>
                    <Label htmlFor='edge-tunnel-port'>{t('port')}</Label>
                    <Input
                      id='edge-tunnel-port'
                      className='font-mono'
                      inputMode='numeric'
                      value={settings.port}
                      aria-invalid={invalid}
                      aria-describedby={
                        invalid ? 'edge-tunnel-port-error' : undefined
                      }
                      disabled={save.isPending}
                      onChange={(event) =>
                        setDraft({ ...settings, port: event.target.value })
                      }
                    />
                    {invalid && (
                      <p
                        id='edge-tunnel-port-error'
                        role='alert'
                        className='text-xs text-destructive'
                      >
                        {t('portRange')}
                      </p>
                    )}
                  </div>
                )}
                {changed && configured > 0 && (
                  <p className='text-xs text-muted-foreground'>
                    {t('settingsHint')}
                  </p>
                )}
                {save.isError && (
                  <ErrorInline
                    message={getErrorMessage(save.error, t('saveFailed'))}
                  />
                )}
                <DialogFooter>
                  <DialogClose asChild>
                    <Button
                      type='button'
                      variant='outline'
                      disabled={save.isPending}
                    >
                      {common('cancel')}
                    </Button>
                  </DialogClose>
                  <Button
                    type='submit'
                    disabled={!changed || save.isPending}
                    aria-busy={save.isPending}
                  >
                    {common('save')}
                  </Button>
                </DialogFooter>
              </form>
            </DialogContent>
          </Dialog>
        </div>
        <dl className='grid grid-cols-2 gap-x-4 gap-y-3 rounded-lg border border-dashed bg-card px-4 py-3 sm:grid-cols-3 sm:gap-x-6 sm:px-5'>
          <div className='col-span-2 min-w-0 border-b border-dashed pb-3 sm:col-span-1 sm:border-0 sm:pb-0'>
            <dt className='text-xs text-muted-foreground'>
              {t('listenerStatus')}
            </dt>
            <dd role='status' className='mt-1.5'>
              <StatusBadge
                tone={
                  listening ? 'success' : configured > 0 ? 'warning' : 'neutral'
                }
              >
                {t(status)}
              </StatusBadge>
            </dd>
          </div>
          <div className='min-w-0 sm:border-l sm:border-dashed sm:pl-5'>
            <dt className='text-xs text-muted-foreground'>
              {t(listening ? 'listener' : 'configuredPort')}
            </dt>
            <dd className='mt-1 font-mono text-sm'>
              {configured > 0 ? t('endpoint', { port: configured }) : '—'}
            </dd>
          </div>
          <div className='min-w-0 sm:border-l sm:border-dashed sm:pl-5'>
            <dt className='text-xs text-muted-foreground'>
              {t('lastAgentHeartbeat')}
            </dt>
            <dd className='mt-1 text-sm tabular-nums'>
              {isMeaningfulTime(node.last_seen_at) ? (
                <time dateTime={node.last_seen_at}>
                  {formatDateTime(node.last_seen_at)}
                </time>
              ) : (
                '—'
              )}
            </dd>
          </div>
        </dl>
      </section>
      <EdgeNodeTunnelObservations nodeId={node.id} />
    </div>
  );
}
