'use client';

import { useState, type ReactNode } from 'react';
import Link from 'next/link';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { RefreshCw, ScrollText, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { PageHeader } from '@/components/common';
import { Button } from '@/components/ui/button';
import { AccessLogService } from '@/lib/services/openflare';
import { CleanupDialog } from './cleanup-dialog';

export function AccessLogHeader({
  title,
  description,
  refreshing,
  onRefresh,
  children,
}: {
  title: string;
  description?: string;
  refreshing: boolean;
  onRefresh: () => void;
  children?: ReactNode;
}) {
  const t = useTranslations('accessLogs');
  const desk = useTranslations('requestDesk');
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const cleanup = useMutation({
    mutationFn: (days: number) =>
      AccessLogService.cleanup({ retention_days: days }),
    onSuccess: async (result) => {
      toast.success(t('cleaned', { count: result.deleted_count }));
      setOpen(false);
      await queryClient.invalidateQueries({
        queryKey: ['openflare', 'access-logs'],
      });
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t('cleanupFailed')),
  });
  return (
    <>
      <PageHeader
        icon={ScrollText}
        title={title}
        description={description}
        actions={
          <>
            <Button variant='outline' size='sm' asChild>
              <Link href='/access-logs'>{desk('title')}</Link>
            </Button>
            {children}
            <Button
              variant='outline'
              size='sm'
              onClick={onRefresh}
              disabled={refreshing}
            >
              <RefreshCw className={refreshing ? 'animate-spin' : undefined} />
              {t('refresh')}
            </Button>
            <Button
              variant='destructive'
              size='sm'
              onClick={() => setOpen(true)}
            >
              <Trash2 />
              {t('cleanup')}
            </Button>
          </>
        }
      />
      <CleanupDialog
        open={open}
        onOpenChange={setOpen}
        onConfirm={(days) => cleanup.mutate(days)}
        loading={cleanup.isPending}
      />
    </>
  );
}
