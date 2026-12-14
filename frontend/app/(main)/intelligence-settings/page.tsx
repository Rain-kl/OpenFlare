'use client';

import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  Activity,
  Pause,
  Play,
  RotateCcw,
  RefreshCw,
  Settings2,
  SlidersHorizontal,
} from 'lucide-react';
import Link from 'next/link';
import { useFormatter, useTranslations } from 'next-intl';
import { RequireAdminAuth } from '@/components/auth/require-auth';
import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  ListActionSwitch,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SectionCard,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { AssessmentTrend } from './components/assessment-trend';
import { Progress } from '@/components/ui/progress';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { AdminSystemConfigService } from '@/lib/services/admin';
import {
  AccessLogService,
  type IntelligenceStatus,
} from '@/lib/services/openflare';

const knownSignalCategories = new Set([
  'attack_block',
  'recon_probing',
  'client_abuse',
  'rate_abuse',
]);

function AnalysisControls({
  data,
  disabled,
  refresh,
}: {
  data: IntelligenceStatus;
  disabled: boolean;
  refresh: () => Promise<unknown>;
}) {
  const t = useTranslations('intelligence');
  const fmt = useFormatter();
  const [errorKey, setErrorKey] = useState<
    'startError' | 'pauseError' | 'replayError' | null
  >(null);
  const start = useMutation({
    mutationFn: () => AccessLogService.startIntelligence(),
    retry: false,
    onMutate: () => setErrorKey(null),
    onError: () => setErrorKey('startError'),
    onSettled: async () => {
      await refresh();
    },
  });
  const pause = useMutation({
    mutationFn: () => AccessLogService.pauseIntelligence(),
    retry: false,
    onMutate: () => setErrorKey(null),
    onError: () => setErrorKey('pauseError'),
    onSettled: async () => {
      await refresh();
    },
  });
  const replay = useMutation({
    mutationFn: () => AccessLogService.replayIntelligence(),
    retry: false,
    onMutate: () => setErrorKey(null),
    onError: () => setErrorKey('replayError'),
    onSettled: async () => {
      await refresh();
    },
  });
  const busy =
    disabled || start.isPending || pause.isPending || replay.isPending;
  const startDisabled =
    busy ||
    !data.enabled ||
    !data.scorer_running ||
    (!data.paused && (data.processing || data.replaying));
  const pauseDisabled = busy || !data.enabled || data.paused;
  const replayDisabled =
    busy ||
    !data.enabled ||
    !data.scorer_running ||
    (!data.paused && (data.processing || data.replaying));
  return (
    <div className='space-y-3 border-t border-dashed pt-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{t('history')}</h3>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={startDisabled}
            onClick={() => start.mutate()}
          >
            <Play className='size-4' />
            {start.isPending ? t('submitting') : t('start')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={pauseDisabled}
            onClick={() => pause.mutate()}
          >
            <Pause className='size-4' />
            {pause.isPending ? t('submitting') : t('pause')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            aria-describedby='replay-scope'
            disabled={replayDisabled}
            onClick={() => replay.mutate()}
          >
            <RotateCcw className='size-4' />
            {replay.isPending
              ? t('submitting')
              : data.replaying
                ? t('replaying')
                : t('replay')}
          </Button>
        </div>
      </div>
      <p
        id='replay-scope'
        className='text-xs leading-relaxed text-muted-foreground'
      >
        {t('replayHint')}
      </p>
      {data.replay_at && (
        <div role='status' className='text-xs text-muted-foreground'>
          {t(data.replaying ? 'requested' : 'finished', {
            at: fmt.dateTime(new Date(data.replay_at), {
              dateStyle: 'short',
              timeStyle: 'medium',
            }),
          })}
        </div>
      )}
      {errorKey && <ErrorInline message={t(errorKey)} />}
    </div>
  );
}

function Analysis({
  data,
  disabled,
  refresh,
}: {
  data: IntelligenceStatus;
  disabled: boolean;
  refresh: () => Promise<unknown>;
}) {
  const t = useTranslations('intelligence');
  const fmt = useFormatter();
  const percent = data.total ? (data.processed * 100) / data.total : 0;
  const state = !data.enabled
    ? 'engineDisabled'
    : data.paused
      ? 'paused'
      : data.failed
        ? 'retrying'
        : !data.scorer_running
          ? 'offline'
          : data.processing
            ? 'processing'
            : data.replaying
              ? 'queued'
              : 'idle';
  const eta = data.eta_seconds;
  return (
    <SectionCard
      title={t('analysis')}
      icon={Activity}
      action={
        <StatusBadge
          dot
          tone={
            state === 'processing' || state === 'queued'
              ? 'info'
              : state === 'idle'
                ? 'success'
                : state === 'paused' || state === 'engineDisabled'
                  ? 'neutral'
                  : 'warning'
          }
        >
          {t(state)}
        </StatusBadge>
      }
      contentClassName='space-y-5'
    >
      <div className='space-y-2'>
        <div className='flex items-center justify-between gap-2 text-sm tabular-nums'>
          <span>
            {data.total
              ? t('progress', {
                  done: fmt.number(data.processed),
                  total: fmt.number(data.total),
                })
              : data.replaying
                ? t('waiting')
                : t('noData')}
          </span>
          {data.total > 0 && (
            <strong>
              {fmt.number(percent / 100, {
                style: 'percent',
                maximumFractionDigits: 1,
              })}
            </strong>
          )}
        </div>
        <Progress aria-label={t('analysis')} value={percent} />
      </div>
      <dl className='grid grid-cols-2 gap-4 text-sm tabular-nums'>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('rate')}</dt>
          <dd className='mt-1 font-medium'>
            {data.rate > 0
              ? t('perSecond', {
                  rate: fmt.number(data.rate, { maximumFractionDigits: 2 }),
                })
              : '—'}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('eta')}</dt>
          <dd className='mt-1 font-medium'>
            {eta === null
              ? '—'
              : eta < 60
                ? t('seconds', { n: eta })
                : t('minutes', { n: Math.ceil(eta / 60) })}
          </dd>
        </div>
      </dl>
      <div className='flex items-center justify-between gap-2 border-t border-dashed pt-4 text-sm'>
        {t('live')}
        <StatusBadge
          dot
          tone={
            data.detector_running
              ? 'success'
              : data.enabled
                ? 'warning'
                : 'neutral'
          }
        >
          {t(
            data.detector_running
              ? 'running'
              : data.enabled
                ? 'offline'
                : 'engineDisabled',
          )}
        </StatusBadge>
      </div>
      <AnalysisControls data={data} disabled={disabled} refresh={refresh} />
    </SectionCard>
  );
}

function Findings({ data }: { data: IntelligenceStatus }) {
  const t = useTranslations('intelligence');
  const fmt = useFormatter();
  const p = useTranslations('ipProfiles');
  return (
    <DataTableFrame
      toolbar={
        <div>
          <h2 className='text-sm font-semibold'>{t('findings')}</h2>
          <p className='mt-1 text-xs text-muted-foreground'>{t('scope')}</p>
        </div>
      }
    >
      {data.findings.length ? (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('source')}</TableHead>
              <TableHead>{p('score')}</TableHead>
              <TableHead>{t('episodes')}</TableHead>
              <TableHead>{p('coverage')}</TableHead>
              <TableHead>{t('last')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {data.findings.map((row) => (
              <TableRow key={row.remote_addr} className='tabular-nums'>
                <TableCell>
                  <Link
                    className='font-mono text-primary underline-offset-4 hover:underline'
                    href={
                      '/ip-profiles?' +
                      new URLSearchParams({
                        remote_addr: row.remote_addr,
                        hours: '720',
                      })
                    }
                  >
                    {row.remote_addr}
                  </Link>
                  {!!row.signals?.length && (
                    <div className='mt-1 flex flex-wrap gap-1'>
                      {row.signals.map((sig) => (
                        <StatusBadge key={sig.category} tone='neutral'>
                          {knownSignalCategories.has(sig.category)
                            ? p(`signalCategories.${sig.category}`)
                            : sig.category}
                        </StatusBadge>
                      ))}
                    </div>
                  )}
                  {row.mixed_traffic && (
                    <div className='mt-1 text-xs text-muted-foreground'>
                      {p('mixedTraffic')}
                    </div>
                  )}
                  {row.window_truncated && (
                    <div className='mt-1 text-xs text-muted-foreground'>
                      {t('limited')}
                    </div>
                  )}
                </TableCell>
                <TableCell className='font-semibold'>{row.score}</TableCell>
                <TableCell>{fmt.number(row.episodes)}</TableCell>
                <TableCell>
                  {fmt.number(row.eligible)} / {fmt.number(row.observed)}
                </TableCell>
                <TableCell>
                  {fmt.dateTime(new Date(row.last_hit), {
                    dateStyle: 'medium',
                    timeStyle: 'medium',
                  })}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        <EmptyInline message={t('empty')} />
      )}
    </DataTableFrame>
  );
}

const policies = {
  enabled: 'intelligence_engine_enabled',
  capture: 'request_detail_capture_enabled',
} as const;

function Settings() {
  const t = useTranslations('intelligence');
  const td = useTranslations('requestDesk');
  const status = useQuery({
    queryKey: ['openflare', 'intelligence'],
    queryFn: () => AccessLogService.intelligence(),
    refetchInterval: 5000,
    retry: false,
    gcTime: 0,
  });
  const update = useMutation({
    mutationFn: async ({
      policy,
      value,
    }: {
      policy: keyof typeof policies;
      value: boolean;
    }) => {
      const key = policies[policy];
      const current = await AdminSystemConfigService.getSystemConfig(key);
      await AdminSystemConfigService.updateSystemConfig(key, {
        value: String(value),
        description: current.description,
      });
    },
    onSettled: async () => {
      await status.refetch();
    },
  });
  const { data } = status;
  return (
    <PageContainer>
      <PageHeader
        icon={Settings2}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <Button
            size='sm'
            variant='outline'
            disabled={status.isFetching || update.isPending}
            onClick={() => void status.refetch()}
          >
            <RefreshCw className='size-4' />
            {td('refresh')}
          </Button>
        }
      />
      {status.isPending && <LoadingStateWithBorder title={td('loading')} />}
      {status.error && (
        <ErrorInline
          message={td('loadFailed')}
          onRetry={() => void status.refetch()}
        />
      )}
      {data && (
        <>
          <AssessmentTrend />
          <div className='grid min-w-0 gap-4 lg:grid-cols-2'>
            <Analysis
              data={data}
              disabled={update.isPending || !!status.error}
              refresh={() => status.refetch()}
            />
            <SectionCard
              title={t('controls')}
              icon={SlidersHorizontal}
              className='min-w-0'
              contentClassName='space-y-4'
            >
              {(['enabled', 'capture'] as const).map((policy) => (
                <div
                  key={policy}
                  className='flex items-center justify-between gap-4 border-b border-dashed pb-4 last:border-0 last:pb-0'
                >
                  <div>
                    <h3 className='text-sm font-medium'>{t(policy)}</h3>
                    <p className='mt-1 text-xs leading-relaxed text-muted-foreground'>
                      {policy === 'enabled'
                        ? t('engineHint')
                        : t('captureHint', { days: data.retention_days })}
                    </p>
                  </div>
                  <ListActionSwitch
                    ariaLabel={t(policy)}
                    checked={data[policy]}
                    disabled={update.isPending || !!status.error}
                    onCheckedChange={(value) =>
                      update.mutate({ policy, value })
                    }
                  />
                </div>
              ))}
              {update.error && <ErrorInline message={t('saveError')} />}
            </SectionCard>
          </div>
          <div className='flex flex-wrap items-center gap-2 text-xs'>
            <h2 className='font-medium'>
              {t('tables', { db: data.database })}
            </h2>
            {data.tables?.length
              ? data.tables.map((name) => (
                  <code
                    key={name}
                    className='break-all rounded border border-dashed px-2 py-1 text-muted-foreground'
                  >
                    {name}
                  </code>
                ))
              : t('noTables')}
          </div>
          <Findings data={data} />
        </>
      )}
    </PageContainer>
  );
}

export default function IntelligenceSettingsPage() {
  return (
    <RequireAdminAuth>
      <Settings />
    </RequireAdminAuth>
  );
}
