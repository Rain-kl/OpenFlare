'use client';

import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowUpRight, Database } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import {
  ConfirmDialog,
  ErrorInline,
  KeyValueGrid,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import services from '@/lib/services';
import { LOG_DB_SWITCH_TASK_TYPE } from '@/lib/services/admin';
import { formatDateTime } from '@/lib/utils';

export const logMigrationQueryKey = ['admin', 'log-migration'] as const;

const databaseNames: Record<string, string> = {
  postgres: 'PostgreSQL',
  sqlite: 'SQLite',
  clickhouse: 'ClickHouse',
};

const executionDisplay = {
  pending: { key: 'statusPending', tone: 'info' },
  running: { key: 'statusRunning', tone: 'info' },
  succeeded: { key: 'statusSucceeded', tone: 'success' },
  failed: { key: 'statusFailed', tone: 'destructive' },
} as const;

export function LogMigration() {
  const t = useTranslations('admin.database.logMigration');
  const tasks = useTranslations('admin.tasks');
  const queryClient = useQueryClient();
  const [confirmation, setConfirmation] = useState<{
    source: string;
    target: string;
  } | null>(null);
  const migration = useQuery({
    queryKey: logMigrationQueryKey,
    queryFn: async () => {
      const result = await services.adminTask.listTaskExecutions({
        task_type: LOG_DB_SWITCH_TASK_TYPE,
        page: 1,
        page_size: 1,
      });
      // Read the current database after the execution status, so a completed
      // execution can be paired with the database it has already switched.
      const status = await services.adminStatus.getLogDatabaseStatus();
      return { status, latest: result.items?.[0] };
    },
    refetchOnWindowFocus: true,
    refetchInterval: ({ state }) => {
      const { status, latest } = state.data ?? {};
      const active =
        status?.migration === 'migrating' ||
        latest?.status === 'pending' ||
        latest?.status === 'running';
      return active ? 4000 : false;
    },
  });
  const dispatch = useMutation({
    mutationFn: (target: string) =>
      services.adminTask.dispatchTask({
        task_type: LOG_DB_SWITCH_TASK_TYPE,
        payload: JSON.stringify({ target }),
      }),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: logMigrationQueryKey }),
        queryClient.invalidateQueries({
          queryKey: ['admin', 'task-executions'],
        }),
      ]);
      setConfirmation(null);
    },
  });

  const status = migration.data?.status;
  const latest = migration.data?.latest;
  const source = status?.active_database ?? '';
  const target = status?.available_targets?.[0];
  const migrating =
    status?.migration === 'migrating' || latest?.status === 'running';
  const queued = latest?.status === 'pending';
  const canStart =
    migration.isSuccess &&
    Boolean(source && target) &&
    !migrating &&
    !queued &&
    !dispatch.isPending;
  const confirmedTarget = confirmation?.target;
  const canConfirm =
    canStart && confirmation?.source === source && confirmedTarget === target;
  const lastExecution = latest && executionDisplay[latest.status];
  const lastExecutionTime = latest?.finished_at || latest?.created_at;

  function databaseSummary(database: string) {
    const days = status?.retention_days?.[database];
    return (
      <div className='space-y-0.5'>
        <p className='text-sm font-semibold'>
          {databaseNames[database] ?? database}
        </p>
        {days != null && (
          <p className='font-normal text-muted-foreground'>
            {t('retentionDays', { days })}
          </p>
        )}
      </div>
    );
  }

  return (
    <section
      id='log-migration'
      aria-labelledby='log-migration-title'
      className='min-w-0 scroll-mt-20 space-y-3 rounded-lg border border-dashed p-4 md:col-span-2'
    >
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='min-w-0 space-y-1'>
          <h2
            id='log-migration-title'
            className='flex items-center gap-1.5 text-xs font-semibold'
          >
            <Database
              aria-hidden='true'
              className='size-4 shrink-0 text-primary'
            />
            {t('title')}
          </h2>
          <p className='text-xs text-muted-foreground'>{t('description')}</p>
        </div>
        {status && !migration.isError && (
          <span role='status'>
            <StatusBadge tone={migrating || queued ? 'info' : 'neutral'}>
              {t(migrating ? 'migrating' : queued ? 'queued' : 'idle')}
            </StatusBadge>
          </span>
        )}
      </div>

      {migration.isPending && <Skeleton className='h-16 w-full' />}
      {migration.isError && (
        <ErrorInline
          message={t('loadFailed')}
          onRetry={() => void migration.refetch()}
        />
      )}
      {status && (
        <>
          <KeyValueGrid
            dashed={false}
            className='gap-0 rounded-lg bg-muted/25'
            items={[
              { label: t('source'), value: databaseSummary(source) },
              {
                label: t('target'),
                value: target ? databaseSummary(target) : t('noTarget'),
              },
            ]}
          />
          <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-3'>
            {lastExecution ? (
              <div className='flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground'>
                <span>{t('latest')}</span>
                <StatusBadge tone={lastExecution.tone}>
                  {tasks(lastExecution.key)}
                </StatusBadge>
                {lastExecutionTime && (
                  <time dateTime={lastExecutionTime} className='tabular-nums'>
                    {formatDateTime(lastExecutionTime)}
                  </time>
                )}
                <Link
                  href='/admin/tasks?tab=executions'
                  className='inline-flex items-center gap-0.5 text-primary underline-offset-4 hover:underline'
                >
                  {t('viewLogs')}
                  <ArrowUpRight aria-hidden='true' className='size-3' />
                </Link>
              </div>
            ) : (
              <p className='text-xs text-muted-foreground'>{t('noHistory')}</p>
            )}
            <ConfirmDialog
              open={confirmation !== null}
              onOpenChange={(open) => {
                if (open && canStart && target) {
                  dispatch.reset();
                  setConfirmation({ source, target });
                } else if (!open && !dispatch.isPending) {
                  setConfirmation(null);
                }
              }}
              tone='default'
              title={t('confirmTitle')}
              description={t('confirmImpact', {
                source: confirmation
                  ? (databaseNames[confirmation.source] ?? confirmation.source)
                  : '',
                target: confirmation
                  ? (databaseNames[confirmation.target] ?? confirmation.target)
                  : '',
              })}
              confirmLabel={t('confirm')}
              loading={dispatch.isPending}
              disabled={!canConfirm}
              onConfirm={() => {
                if (canConfirm && confirmedTarget)
                  dispatch.mutate(confirmedTarget);
              }}
              trigger={
                <Button className='ml-auto' size='sm' disabled={!canStart}>
                  {t('start')}
                </Button>
              }
            >
              {dispatch.isError && <ErrorInline message={t('startFailed')} />}
              {confirmation &&
                !dispatch.isPending &&
                !dispatch.isError &&
                !canConfirm && <ErrorInline message={t('statusChanged')} />}
            </ConfirmDialog>
          </div>
        </>
      )}
    </section>
  );
}
