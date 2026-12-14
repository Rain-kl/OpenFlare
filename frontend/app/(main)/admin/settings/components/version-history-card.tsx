'use client';

import { useQuery } from '@tanstack/react-query';
import { History, RefreshCw } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  SectionCard,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type { AppLocale } from '@/i18n/config';
import services from '@/lib/services';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

function formatVersionLabel(version: string): string {
  const trimmed = version.trim();
  if (!trimmed) return '-';
  return trimmed.startsWith('v') ? trimmed : `v${trimmed}`;
}

export function VersionHistoryCard() {
  const t = useTranslations('settings.info.history');
  const locale = useLocale() as AppLocale;

  const historyQuery = useQuery({
    queryKey: ['admin', 'update', 'history'],
    queryFn: () => services.adminStatus.getVersionUpgrades(),
    staleTime: 60 * 1000,
  });

  const items = historyQuery.data?.items ?? [];

  // Let the neighboring version card set the desktop grid row height.
  return (
    <SectionCard
      title={t('title')}
      className='min-w-0 lg:[contain:size]'
      contentClassName='flex min-h-0 flex-1 flex-col'
      icon={History}
      action={
        <Button
          type='button'
          variant='ghost'
          size='sm'
          disabled={historyQuery.isFetching}
          onClick={() => historyQuery.refetch()}
        >
          {historyQuery.isFetching ? (
            <Spinner data-icon='inline-start' />
          ) : (
            <RefreshCw data-icon='inline-start' />
          )}
          {t('refresh')}
        </Button>
      }
    >
      {historyQuery.isLoading ? (
        <LoadingStateWithBorder title={t('loading')} />
      ) : historyQuery.isError ? (
        <ErrorInline
          message={getErrorMessage(historyQuery.error, t('loadFailed'))}
          onRetry={() => historyQuery.refetch()}
        />
      ) : items.length === 0 ? (
        <EmptyStateWithBorder
          icon={History}
          title={t('emptyTitle')}
          description={t('emptyDesc')}
          compact
        />
      ) : (
        <DataTableFrame
          className='min-h-0'
          frameClassName='flex min-h-0 flex-col'
        >
          <Table
            className='table-fixed'
            containerProps={{
              role: 'region',
              'aria-label': t('title'),
              tabIndex: 0,
              className:
                'max-h-96 min-h-0 overflow-auto focus-visible:outline focus-visible:-outline-offset-2 focus-visible:outline-ring lg:max-h-none',
            }}
          >
            <TableHeader className='sticky top-0 z-10 bg-background'>
              <TableRow>
                <TableHead className='w-1/5 whitespace-normal'>
                  {t('colVersion')}
                </TableHead>
                <TableHead className='whitespace-normal'>
                  {t('colSummary')}
                </TableHead>
                <TableHead className='w-1/3 whitespace-normal'>
                  {t('colAppliedAt')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((item) => (
                <TableRow key={item.id}>
                  <TableCell className='align-top font-mono text-xs font-semibold tabular-nums wrap-anywhere whitespace-normal'>
                    {formatVersionLabel(item.version)}
                  </TableCell>
                  <TableCell className='align-top wrap-anywhere whitespace-normal'>
                    <div className='space-y-1'>
                      {item.title ? (
                        <p className='text-xs font-medium text-foreground'>
                          {item.title}
                        </p>
                      ) : null}
                      <p className='text-xs leading-relaxed whitespace-pre-line text-muted-foreground'>
                        {item.summary.trim() || t('noSummary')}
                      </p>
                    </div>
                  </TableCell>
                  <TableCell className='align-top font-mono text-xs tabular-nums wrap-anywhere whitespace-normal text-muted-foreground'>
                    {item.applied_at ? (
                      <time dateTime={item.applied_at}>
                        {formatDateTime(item.applied_at, locale)}
                      </time>
                    ) : (
                      '-'
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DataTableFrame>
      )}
    </SectionCard>
  );
}
