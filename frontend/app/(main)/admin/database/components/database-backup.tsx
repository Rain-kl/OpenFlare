'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Download } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import { ErrorInline, StatusBadge } from '@/components/common';
import { Button } from '@/components/ui/button';
import services from '@/lib/services';
import { DATABASE_EXPORT_TASK_TYPE } from '@/lib/services/admin';
import { formatBytes } from '@/lib/utils/metrics';

export const databaseBackupQueryKey = ['admin', 'database-backup'] as const;
const databaseBackupType = 'database_backup';

export function DatabaseBackup() {
  const t = useTranslations('admin.database.backup');
  const tasks = useTranslations('admin.tasks');
  const queryClient = useQueryClient();
  const backup = useQuery({
    queryKey: databaseBackupQueryKey,
    queryFn: async () => {
      const executions = await services.adminTask.listTaskExecutions({
        task_type: DATABASE_EXPORT_TASK_TYPE,
        page: 1,
        page_size: 1,
      });
      const files = await services.adminUpload.listUploads(
        1,
        1,
        undefined,
        databaseBackupType,
      );
      return { latest: executions.items?.[0], file: files.items?.[0] };
    },
    refetchOnWindowFocus: true,
    refetchInterval: ({ state }) => {
      const status = state.data?.latest?.status;
      return status === 'pending' || status === 'running' ? 4000 : false;
    },
  });
  const enqueue = useMutation({
    mutationFn: () =>
      services.adminTask.dispatchTask({ task_type: DATABASE_EXPORT_TASK_TYPE }),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: databaseBackupQueryKey }),
        queryClient.invalidateQueries({
          queryKey: ['admin', 'task-executions'],
        }),
      ]);
    },
  });

  const { latest, file } = backup.data ?? {};
  const status = latest?.status;
  const active = status === 'pending' || status === 'running';
  const statusLabels = {
    pending: tasks('statusPending'),
    running: tasks('statusRunning'),
    succeeded: tasks('statusSucceeded'),
    failed: tasks('statusFailed'),
  };

  return (
    <section
      id='database-backup'
      aria-labelledby='database-backup-title'
      className='min-w-0 scroll-mt-20 space-y-3 rounded-lg border border-dashed p-4'
    >
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <div className='min-w-0 space-y-1'>
          <h2
            id='database-backup-title'
            className='flex items-center gap-1.5 text-xs font-semibold'
          >
            <Download aria-hidden='true' className='size-4 text-primary' />
            {t('title')}
          </h2>
          <p className='text-xs text-muted-foreground'>{t('description')}</p>
        </div>
        <Button
          size='sm'
          variant='outline'
          disabled={!backup.isSuccess || active || enqueue.isPending}
          onClick={() => enqueue.mutate()}
        >
          {t('start')}
        </Button>
      </div>

      {backup.isError && (
        <ErrorInline
          message={t('loadFailed')}
          onRetry={() => void backup.refetch()}
        />
      )}
      {enqueue.isError && <ErrorInline message={t('startFailed')} />}
      {status && (
        <div className='flex flex-wrap items-center gap-2 text-xs'>
          <span role='status'>
            <StatusBadge
              tone={
                status === 'failed'
                  ? 'destructive'
                  : active
                    ? 'info'
                    : 'success'
              }
            >
              {statusLabels[status]}
            </StatusBadge>
          </span>
          {status === 'failed' && (
            <Link
              href='/admin/tasks?tab=executions'
              className='text-primary hover:underline'
            >
              {t('viewLogs')}
            </Link>
          )}
        </div>
      )}
      {file ? (
        <div className='flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/30 p-2.5'>
          <div className='min-w-0'>
            <p className='font-mono text-xs font-medium wrap-anywhere'>
              {file.file_name}
            </p>
            <p className='text-xs text-muted-foreground tabular-nums'>
              {formatBytes(file.file_size)}
            </p>
          </div>
          <Button asChild variant='secondary' size='sm'>
            <a
              href={services.adminUpload.getDownloadUrl(file.id)}
              download={file.file_name}
            >
              {t('download')}
            </a>
          </Button>
        </div>
      ) : (
        status === 'succeeded' && (
          <p className='text-xs text-muted-foreground'>{t('noFile')}</p>
        )
      )}
    </section>
  );
}
