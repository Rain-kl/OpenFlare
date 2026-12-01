'use client';

import { useEffect, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Activity, LoaderCircle } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { ErrorInline, StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  NetworkToolsService,
  type NetToolsProbeTaskState,
  type TopologyNode,
} from '@/lib/services/openflare';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

export function TopologyDiagnostics({
  target,
  nodes,
  onMeasured,
}: {
  target: TopologyNode;
  nodes: TopologyNode[];
  onMeasured: (
    source: TopologyNode,
    target: TopologyNode,
    task: NetToolsProbeTaskState,
  ) => void;
}) {
  const t = useTranslations('networkTopology');
  const [sourceId, setSourceId] = useState('');
  const [started, setStarted] = useState<{
    task: NetToolsProbeTaskState;
    source: TopologyNode;
  }>();
  const sources = nodes.filter(
    (node) =>
      node.kind === 'edge' && node.status === 'online' && node.id !== target.id,
  );
  const source = sources.find((node) => node.id === sourceId) ?? sources[0];
  const probe = useMutation({
    mutationFn: async (origin: TopologyNode) => ({
      source: origin,
      task:
        target.kind === 'compute'
          ? await NetworkToolsService.diagnoseCompute(
              origin.ref_id,
              target.ref_id,
            )
          : await NetworkToolsService.dispatchPing({
              target: target.address ?? '',
              node_ids: [origin.node_id ?? ''],
              protocol: target.port ? 'tcp' : 'icmp',
              port: target.port,
              count: 3,
              interval_ms: 250,
              timeout_ms: 2000,
            }),
    }),
    onSuccess: (result) => {
      setStreamFailed(false);
      setStarted(result);
      if (result.task.status !== 'running') {
        onMeasured(result.source, target, result.task);
      }
    },
  });
  const [streamVersion, setStreamVersion] = useState(0);
  const [streamFailed, setStreamFailed] = useState(false);
  const runningTaskId =
    started?.task.status === 'running' ? started.task.task_id : undefined;
  useEffect(() => {
    if (!runningTaskId) return;
    const stream = NetworkToolsService.openProbe(runningTaskId);
    stream.addEventListener('probe', (event: MessageEvent<string>) => {
      try {
        const next = JSON.parse(event.data) as NetToolsProbeTaskState;
        setStreamFailed(false);
        if (next.status === 'running') return;
        stream.close();
        setStarted((current) =>
          current?.task.task_id === runningTaskId
            ? { ...current, task: next }
            : current,
        );
      } catch {
        failed();
      }
    });
    const failed = () => {
      stream.close();
      setStreamFailed(true);
    };
    stream.onerror = failed;
    stream.addEventListener('probe-unavailable', failed);
    return () => stream.close();
  }, [runningTaskId, streamVersion]);
  const task = started?.task;
  const result = task?.nodes[0];
  const running = probe.isPending || (!!runningTaskId && !streamFailed);
  const canProbe =
    target.kind === 'compute' ||
    (target.kind !== 'connector' && Boolean(target.address));
  const resultLabels: Record<string, string> = {
    noCandidatePaths: t('noComputePath'),
    computeProbeBusy: t('probeBusy'),
    computeProbeClientUnavailable: t('probeFailed'),
  };

  return (
    <section className='space-y-3 border-t border-dashed pt-4'>
      <h3 className='text-sm font-semibold'>{t('diagnostics')}</h3>
      {canProbe ? (
        <>
          <div className='space-y-1.5'>
            <Label htmlFor='topology-probe-edge'>{t('probeSource')}</Label>
            <Select
              value={source?.id ?? ''}
              onValueChange={setSourceId}
              disabled={!sources.length || running}
            >
              <SelectTrigger
                id='topology-probe-edge'
                className='w-full min-w-0'
              >
                <SelectValue placeholder={t('noOnlineEdge')} />
              </SelectTrigger>
              <SelectContent>
                {sources.map((node) => (
                  <SelectItem key={node.id} value={node.id}>
                    {node.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <p className='text-xs leading-relaxed text-muted-foreground'>
            {t(
              target.kind === 'compute'
                ? 'computeProbeHint'
                : target.port
                  ? 'tcpProbeHint'
                  : 'icmpProbeHint',
            )}
          </p>
          <Button
            size='sm'
            className='w-full'
            disabled={!source || running}
            onClick={() => {
              if (!source) return;
              setStarted(undefined);
              probe.mutate(source);
            }}
          >
            {running ? (
              <LoaderCircle data-icon='inline-start' className='animate-spin' />
            ) : (
              <Activity data-icon='inline-start' />
            )}
            {t(running ? 'probeRunning' : 'probe')}
          </Button>
        </>
      ) : (
        <p className='text-sm text-muted-foreground'>
          {t(
            target.kind === 'connector'
              ? 'connectorProbeHint'
              : 'noProbeAddress',
          )}
        </p>
      )}
      {probe.isError && (
        <ErrorInline message={getErrorMessage(probe.error, t('probeFailed'))} />
      )}
      {streamFailed && (
        <ErrorInline
          message={t('probeResultFailed')}
          onRetry={() => {
            setStreamFailed(false);
            setStreamVersion((current) => current + 1);
          }}
        />
      )}
      {task && task.status !== 'running' && result && (
        <div
          className='space-y-2.5 rounded-lg border border-dashed p-3'
          aria-live='polite'
        >
          <p className='text-xs font-medium wrap-anywhere'>
            {started?.source.name} → {target.name}
          </p>
          {result.finished_at && (
            <p className='text-xs text-muted-foreground'>
              {formatDateTime(result.finished_at)}
            </p>
          )}
          {result.error && (
            <p className='text-sm text-destructive'>
              {resultLabels[result.error] ??
                (result.status === 'offline'
                  ? t('edgeDisconnected')
                  : result.status === 'timeout'
                    ? t('edgeProbeTimeout')
                    : t('probeFailed'))}
            </p>
          )}
          {result.compute?.map((path, index) => {
            const relayNode = path.relay_id
              ? nodes.find(
                  (node) =>
                    node.kind === 'relay' && node.ref_id === path.relay_id,
                )
              : undefined;
            const pathKind =
              path.path_kind ?? (path.relay_id ? 'relay' : 'direct');
            const pathLabel =
              pathKind === 'local_unix'
                ? t('pathKind.local_unix')
                : pathKind === 'relay'
                  ? `${relayNode?.name ?? t('kind.relay')} · ${t('pathKind.relay')}`
                  : t('pathKind.direct');
            const outcomeTone =
              path.outcome === 'connected'
                ? 'success'
                : path.diagnostic_code === 'executor_not_ready' ||
                    path.outcome === 'executor_not_ready'
                  ? 'warning'
                  : 'destructive';
            return (
              <div
                key={`${pathKind}:${path.relay_id ?? 0}:${index}`}
                className='flex flex-col gap-1 border-t border-dashed pt-2 text-xs'
              >
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='min-w-0 font-medium wrap-anywhere'>
                    {pathLabel}
                  </span>
                  <StatusBadge tone={outcomeTone}>
                    {t.has(`outcome.${path.outcome}`)
                      ? t(`outcome.${path.outcome}`)
                      : t('probeFailed')}
                  </StatusBadge>
                </div>
                <div className='flex flex-wrap items-center justify-between gap-2 text-muted-foreground tabular-nums'>
                  <span>
                    {path.rtt_ms !== undefined && path.rtt_ms > 0
                      ? t('milliseconds', {
                          value: Number(path.rtt_ms.toFixed(1)),
                        })
                      : path.http_code
                        ? `HTTP ${path.http_code}`
                        : '—'}
                  </span>
                  {path.diagnostic_code &&
                    t.has(`diagnostic.${path.diagnostic_code}`) && (
                      <span>{t(`diagnostic.${path.diagnostic_code}`)}</span>
                    )}
                </div>
                {path.detail && (
                  <p className='text-[11px] text-muted-foreground wrap-anywhere'>
                    {path.detail}
                  </p>
                )}
              </div>
            );
          })}
          {result.ping && (
            <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
              <StatusBadge
                tone={result.ping.received ? 'success' : 'destructive'}
              >
                {t(result.ping.received ? 'status.connected' : 'status.failed')}
              </StatusBadge>
              <span className='tabular-nums'>
                {result.ping.received
                  ? t('milliseconds', {
                      value: Number(result.ping.avg_ms.toFixed(1)),
                    })
                  : '—'}
              </span>
              <span className='text-muted-foreground'>
                {t('probeReplies', {
                  received: result.ping.received,
                  sent: result.ping.sent,
                })}
              </span>
            </div>
          )}
          {!result.error && (result.compute?.length || result.ping) ? (
            <Button
              variant='outline'
              size='sm'
              className='w-full'
              onClick={() => {
                if (started) onMeasured(started.source, target, task);
              }}
            >
              {t('showMeasurement')}
            </Button>
          ) : null}
        </div>
      )}
    </section>
  );
}
