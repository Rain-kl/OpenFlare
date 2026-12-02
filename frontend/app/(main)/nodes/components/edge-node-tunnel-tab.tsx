'use client';

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import { ErrorInline, SectionCard, StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { NodeService, type NodeItem } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

export function EdgeNodeTunnelTab({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes.tunnel');
  const common = useTranslations('common');
  const queryClient = useQueryClient();
  const configured = node.tunnel_ingress_port ?? 0;
  const [draft, setDraft] = useState<string | null>(null);
  const value = draft ?? String(configured);
  const port = Number(value);
  const valid = /^\d+$/.test(value) && port <= 65535;
  const save = useMutation({
    mutationFn: (port: number) =>
      NodeService.setTunnelIngressPort(node.id, port),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['openflare', 'nodes'] });
      setDraft(null);
    },
  });
  const listening =
    node.status === 'online' && node.tunnel_ingress_live_port === configured;
  const status =
    configured === 0 ? 'disabled' : listening ? 'listening' : 'waiting';

  return (
    <SectionCard title={t('title')}>
      <form
        className='space-y-4'
        onSubmit={(event) => {
          event.preventDefault();
          if (valid && port !== configured) save.mutate(port);
        }}
      >
        <StatusBadge
          tone={listening && configured !== 0 ? 'success' : 'neutral'}
        >
          {t(status)}
        </StatusBadge>
        <div className='space-y-2'>
          <Label htmlFor='edge-tunnel-port'>{t('port')}</Label>
          <Input
            id='edge-tunnel-port'
            aria-describedby='edge-tunnel-port-hint'
            className='w-36 tabular-nums'
            type='number'
            min={0}
            max={65535}
            step={1}
            value={value}
            disabled={save.isPending}
            onChange={(event) => setDraft(event.target.value)}
          />
          <p
            id='edge-tunnel-port-hint'
            className='text-sm text-muted-foreground'
          >
            {t('portHint')}
          </p>
        </div>
        {save.isError && (
          <ErrorInline message={getErrorMessage(save.error, t('saveFailed'))} />
        )}
        <Button
          type='submit'
          disabled={!valid || port === configured || save.isPending}
        >
          {common('save')}
        </Button>
      </form>
    </SectionCard>
  );
}
