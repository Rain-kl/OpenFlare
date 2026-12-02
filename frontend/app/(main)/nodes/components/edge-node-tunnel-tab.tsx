'use client';

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import {
  ErrorInline,
  KeyValueGrid,
  SectionCard,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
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
        <div className='flex flex-wrap items-center gap-x-3 gap-y-2'>
          <h2 id='edge-tunnel-status' className='font-semibold'>
            {t('title')}
          </h2>
          <span role='status'>
            <StatusBadge
              tone={
                listening ? 'success' : configured > 0 ? 'warning' : 'neutral'
              }
            >
              {t(status)}
            </StatusBadge>
          </span>
        </div>
        <KeyValueGrid
          columns={2}
          dashed={false}
          className='rounded-lg border border-dashed'
          items={[
            {
              label: t('listener'),
              value: listening ? t('endpoint', { port: configured }) : '—',
              mono: true,
            },
            {
              label: t('lastAgentHeartbeat'),
              value: isMeaningfulTime(node.last_seen_at)
                ? formatDateTime(node.last_seen_at)
                : '—',
            },
          ]}
        />
      </section>

      <SectionCard title={t('settingsTitle')} className='gap-2'>
        <form
          className='space-y-4'
          onSubmit={(event) => {
            event.preventDefault();
            if (changed && !save.isPending) save.mutate(port);
          }}
        >
          <div className='flex flex-wrap items-end gap-x-5 gap-y-3'>
            <div className='flex min-h-9 items-center gap-2'>
              <Checkbox
                id='edge-tunnel-enabled'
                checked={settings.enabled}
                disabled={save.isPending}
                aria-describedby='edge-tunnel-settings-hint'
                onCheckedChange={(checked) =>
                  setDraft({ ...settings, enabled: checked === true })
                }
              />
              <Label htmlFor='edge-tunnel-enabled'>{t('enableIngress')}</Label>
            </div>
            {settings.enabled && (
              <div className='w-full space-y-2 sm:w-40'>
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
              </div>
            )}
            <div className='flex min-h-9 flex-wrap items-center gap-2'>
              <Button
                type='submit'
                size='sm'
                disabled={!changed || save.isPending}
                aria-busy={save.isPending}
              >
                {common('save')}
              </Button>
              {(changed || invalid || save.isError) && (
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  disabled={save.isPending}
                  onClick={() => {
                    setDraft(null);
                    save.reset();
                  }}
                >
                  {common('cancel')}
                </Button>
              )}
            </div>
          </div>
          <p
            id='edge-tunnel-settings-hint'
            className='text-sm text-muted-foreground'
          >
            {t('settingsHint')}
          </p>
          {invalid && (
            <p
              id='edge-tunnel-port-error'
              role='alert'
              className='text-sm text-destructive'
            >
              {t('portRange')}
            </p>
          )}
          {save.isError && (
            <ErrorInline
              message={getErrorMessage(save.error, t('saveFailed'))}
            />
          )}
        </form>
      </SectionCard>
      <EdgeNodeTunnelObservations nodeId={node.id} />
    </div>
  );
}
