'use client';

import { useEffect, useRef, useState } from 'react';
import { ScrollText } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  ComputeService,
  type ComputeRuntimeLog,
} from '@/lib/services/openflare/compute';

type ConnectionStatus =
  | 'idle'
  | 'connecting'
  | 'connected'
  | 'disconnected'
  | 'failed';
const maxEntries = 500;

export function LogsTab({ projectId }: { projectId: number }) {
  const t = useTranslations('compute.runtimeLogs');
  const format = useFormatter();
  const [status, setStatus] = useState<ConnectionStatus>('idle');
  const [entries, setEntries] = useState<ComputeRuntimeLog[]>([]);
  const [channel, setChannel] = useState('');
  const source = useRef<EventSource | null>(null);
  const viewport = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const live = status === 'connecting' || status === 'connected';
  const visible = channel
    ? entries.filter((entry) => entry.stream === channel)
    : entries;

  useEffect(
    () => () => {
      source.current?.close();
      source.current = null;
    },
    [],
  );

  useEffect(() => {
    const pane = viewport.current;
    if (pane && follow.current) pane.scrollTop = pane.scrollHeight;
  }, [entries, channel]);

  function connect() {
    if (source.current) return;
    let stream: EventSource;
    try {
      stream = ComputeService.openRuntimeLogs(projectId);
    } catch {
      setStatus('failed');
      return;
    }
    source.current = stream;
    follow.current = true;
    setStatus('connecting');
    let ready = false;
    stream.addEventListener('ready', () => {
      if (source.current !== stream) return;
      ready = true;
      setStatus('connected');
    });
    stream.addEventListener('logs', (event: MessageEvent<string>) => {
      if (source.current !== stream) return;
      try {
        const batch = JSON.parse(event.data) as ComputeRuntimeLog[];
        setEntries((previous) => [...previous, ...batch].slice(-maxEntries));
      } catch {
        disconnect('failed');
      }
    });
    stream.onerror = () => {
      if (source.current === stream)
        disconnect(ready ? 'disconnected' : 'failed');
    };
  }

  function disconnect(next: ConnectionStatus) {
    source.current?.close();
    source.current = null;
    setStatus(next);
  }

  return (
    <section
      aria-labelledby='compute-runtime-logs'
      className='flex min-w-0 flex-col gap-3'
    >
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <div className='min-w-0'>
          <h2 id='compute-runtime-logs' className='text-sm font-semibold'>
            {t('title')}
          </h2>
          <p className='text-xs text-muted-foreground'>{t('description')}</p>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <span role='status'>
            <StatusBadge tone={status === 'connected' ? 'success' : 'neutral'}>
              {t(status)}
            </StatusBadge>
          </span>
          <select
            aria-label={t('filter')}
            className='h-8 rounded-md border border-dashed bg-background px-2 text-sm'
            value={channel}
            onChange={(event) => {
              follow.current = true;
              setChannel(event.target.value);
            }}
          >
            <option value=''>{t('allStreams')}</option>
            <option value='stdout'>stdout</option>
            <option value='stderr'>stderr</option>
          </select>
          <Button
            size='sm'
            variant={live ? 'outline' : 'default'}
            onClick={() => (live ? disconnect('disconnected') : connect())}
          >
            {t(live ? 'disconnect' : 'connect')}
          </Button>
        </div>
      </div>
      {status === 'failed' && <ErrorInline message={t('connectionFailed')} />}
      {visible.length ? (
        <pre
          ref={viewport}
          tabIndex={0}
          aria-label={t('title')}
          className='h-[min(60vh,36rem)] overflow-auto rounded-lg border border-dashed bg-muted/30 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap wrap-anywhere'
          onScroll={({ currentTarget: pane }) => {
            follow.current =
              pane.scrollHeight - pane.scrollTop - pane.clientHeight < 24;
          }}
        >
          {visible
            .map(
              (entry) =>
                `${format.dateTime(entry.time_ms, { timeStyle: 'medium' })}  ${entry.node_id}  #${entry.deployment_id}  ${entry.stream}  ${entry.message}`,
            )
            .join('\n')}
        </pre>
      ) : (
        <EmptyStateWithBorder
          icon={ScrollText}
          description={t(
            entries.length ? 'noMatchingLogs' : live ? 'waiting' : 'empty',
          )}
        />
      )}
    </section>
  );
}
