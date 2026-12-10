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
  StatusBadge,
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
import type { VersionHistoryItem } from '@/lib/services/admin';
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

  const renderApplyBadge = (item: VersionHistoryItem) => {
    if (item.apply_error) {
      return (
        <StatusBadge tone='destructive' dot>
          {t('applyFailed')}
        </StatusBadge>
      );
    }
    if (item.is_applied) {
      return (
        <StatusBadge tone='success' dot>
          {t('applied')}
        </StatusBadge>
      );
    }
    return (
      <StatusBadge tone='warning' dot>
        {t('pendingApply')}
      </StatusBadge>
    );
  };

  const renderConfirmBadge = (item: VersionHistoryItem) => {
    if (item.notice_kind === 'silent') {
      return <StatusBadge tone='neutral'>{t('silentNotice')}</StatusBadge>;
    }
    if (item.notice_scope === 'all_users') {
      return (
        <StatusBadge tone={item.ack_count > 0 ? 'info' : 'warning'}>
          {t('ackCount', { count: item.ack_count })}
        </StatusBadge>
      );
    }
    if (item.is_confirmed) {
      return <StatusBadge tone='success'>{t('confirmed')}</StatusBadge>;
    }
    return <StatusBadge tone='warning'>{t('awaitingConfirm')}</StatusBadge>;
  };

  const renderKindLabel = (kind: VersionHistoryItem['notice_kind']) => {
    switch (kind) {
      case 'consent':
        return t('kindConsent');
      case 'silent':
        return t('kindSilent');
      default:
        return t('kindUpgrade');
    }
  };

  return (
    <SectionCard
      title={t('title')}
      description={t('description')}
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
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className='w-32'>{t('colVersion')}</TableHead>
                <TableHead className='w-40'>{t('colType')}</TableHead>
                <TableHead>{t('colSummary')}</TableHead>
                <TableHead className='w-32'>{t('colApplyStatus')}</TableHead>
                <TableHead className='w-36'>{t('colConfirmStatus')}</TableHead>
                <TableHead className='w-44'>{t('colAppliedAt')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((item) => (
                <TableRow key={item.id}>
                  <TableCell className='align-top font-mono text-xs font-semibold tabular-nums'>
                    {formatVersionLabel(item.version)}
                  </TableCell>
                  <TableCell className='align-top'>
                    <div className='flex flex-wrap gap-1'>
                      <StatusBadge
                        tone={
                          item.notice_kind === 'consent' ? 'info' : 'neutral'
                        }
                      >
                        {renderKindLabel(item.notice_kind)}
                      </StatusBadge>
                      <StatusBadge tone='neutral'>
                        {item.notice_scope === 'all_users'
                          ? t('scopeAllUsers')
                          : t('scopeAdmin')}
                      </StatusBadge>
                    </div>
                  </TableCell>
                  <TableCell className='max-w-md align-top whitespace-normal'>
                    <div className='space-y-1'>
                      {item.title ? (
                        <p className='text-xs font-medium text-foreground'>
                          {item.title}
                        </p>
                      ) : null}
                      <p className='text-xs leading-relaxed text-muted-foreground'>
                        {item.summary.trim() || t('noSummary')}
                      </p>
                      {item.apply_error ? (
                        <p className='font-mono text-[11px] break-all text-destructive'>
                          {item.apply_error}
                        </p>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell className='align-top'>
                    {renderApplyBadge(item)}
                  </TableCell>
                  <TableCell className='align-top'>
                    {renderConfirmBadge(item)}
                  </TableCell>
                  <TableCell className='align-top font-mono text-xs tabular-nums text-muted-foreground'>
                    {item.applied_at
                      ? formatDateTime(item.applied_at, locale)
                      : '-'}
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
