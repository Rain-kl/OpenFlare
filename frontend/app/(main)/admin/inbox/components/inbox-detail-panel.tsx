// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useEffect, useRef } from 'react';
import Link from 'next/link';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, ArrowUpRight, Mail, MailOpen } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorDisplay,
  InboxPriorityBadge,
  LoadingState,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  INBOX_DETAIL_QUERY_KEY,
  INBOX_MESSAGES_QUERY_KEY,
  INBOX_SUMMARY_QUERY_KEY,
  isSafeInternalLink,
  useInboxSourceLabel,
} from '@/hooks/use-inbox';
import { InboxService, type InboxMessage } from '@/lib/services/inbox';
import { formatDateTime, getErrorMessage } from '@/lib/utils';

export interface InboxDetailPanelProps {
  messageId: number | null;
  onBack: () => void;
}

export function InboxDetailPanel({ messageId, onBack }: InboxDetailPanelProps) {
  const t = useTranslations('admin.inbox');
  const getSourceLabel = useInboxSourceLabel();
  const queryClient = useQueryClient();
  const titleRef = useRef<HTMLHeadingElement>(null);
  const autoMarkedIdsRef = useRef<Set<number>>(new Set());
  const prevMessageIdRef = useRef<number | null>(null);
  const lastFocusedMessageIdRef = useRef<number | null>(null);

  useEffect(() => {
    if (prevMessageIdRef.current !== messageId) {
      autoMarkedIdsRef.current.clear();
      prevMessageIdRef.current = messageId;
    }
    if (messageId === null) {
      lastFocusedMessageIdRef.current = null;
    }
  }, [messageId]);

  const detailQuery = useQuery({
    queryKey: [...INBOX_DETAIL_QUERY_KEY, messageId],
    queryFn: () => InboxService.getMessage(messageId as number),
    enabled: messageId !== null && messageId > 0,
    retry: false,
  });

  const updateReadStateMutation = useMutation({
    mutationFn: ({
      id,
      read,
    }: {
      id: number;
      read: boolean;
      silent?: boolean;
    }) => InboxService.setReadState(id, read),
    onSuccess: (updated, variables) => {
      queryClient.setQueryData(
        [...INBOX_DETAIL_QUERY_KEY, updated.id],
        updated,
      );
      queryClient.invalidateQueries({ queryKey: INBOX_SUMMARY_QUERY_KEY });
      queryClient.invalidateQueries({ queryKey: INBOX_MESSAGES_QUERY_KEY });
      if (!variables.silent) {
        toast.success(updated.read ? t('markedAsRead') : t('markedAsUnread'));
      }
    },
    onError: (err: unknown, variables) => {
      if (!variables.silent) {
        toast.error(getErrorMessage(err, t('operationFailed')));
      }
    },
  });

  const detail: InboxMessage | undefined = detailQuery.data;

  // Automatically mark a newly opened unread message as read once per selection.
  // Keeping the ID in autoMarkedIdsRef ensures manually toggling back to unread
  // does not immediately re-mark it as read.
  const mutateReadState = updateReadStateMutation.mutate;
  useEffect(() => {
    if (!detail || detail.id !== messageId) return;
    if (lastFocusedMessageIdRef.current !== detail.id) {
      lastFocusedMessageIdRef.current = detail.id;
      titleRef.current?.focus({ preventScroll: true });
    }
    if (detail.read || autoMarkedIdsRef.current.has(detail.id)) return;
    autoMarkedIdsRef.current.add(detail.id);
    mutateReadState({ id: detail.id, read: true, silent: true });
  }, [detail, messageId, mutateReadState]);

  if (messageId === null) {
    return (
      <div className='flex h-full flex-col items-center justify-center gap-3 p-8 text-center text-muted-foreground'>
        <MailOpen className='size-7' aria-hidden='true' />
        <p className='text-sm'>{t('selectPrompt')}</p>
      </div>
    );
  }

  if (detailQuery.isLoading) {
    return (
      <div className='p-6'>
        <LoadingState
          icon={MailOpen}
          description={t('loadingDetail')}
          className='py-16'
        />
      </div>
    );
  }

  if (detailQuery.isError || !detail) {
    return (
      <div className='p-6'>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          data-testid='inbox-detail-back'
          onClick={onBack}
          className='mb-4 gap-1.5 px-0 text-muted-foreground md:hidden'
        >
          <ArrowLeft className='size-4' aria-hidden='true' />
          <span>{t('backToList')}</span>
        </Button>
        <ErrorDisplay
          title={t('detailNotFound')}
          message={getErrorMessage(detailQuery.error, t('detailLoadError'))}
          onRetry={() => void detailQuery.refetch()}
        />
      </div>
    );
  }

  const hasSafeLink = isSafeInternalLink(detail.link);

  return (
    <article
      data-testid='inbox-detail-panel'
      className='flex h-full flex-col overflow-y-auto p-5 sm:p-7'
    >
      <Button
        type='button'
        variant='ghost'
        size='sm'
        data-testid='inbox-detail-back'
        onClick={onBack}
        className='mb-4 w-fit gap-1.5 px-0 text-muted-foreground md:hidden'
      >
        <ArrowLeft className='size-4' aria-hidden='true' />
        <span>{t('backToList')}</span>
      </Button>

      <div className='flex flex-wrap items-center justify-between gap-3'>
        <InboxPriorityBadge priority={detail.priority} showLabel />
        <Button
          type='button'
          variant='ghost'
          size='sm'
          data-testid='inbox-toggle-read'
          disabled={updateReadStateMutation.isPending}
          onClick={() =>
            updateReadStateMutation.mutate({
              id: detail.id,
              read: !detail.read,
            })
          }
          className='gap-1.5 text-xs text-muted-foreground hover:text-foreground'
        >
          {detail.read ? (
            <Mail className='size-3.5' aria-hidden='true' />
          ) : (
            <MailOpen className='size-3.5' aria-hidden='true' />
          )}
          <span>{detail.read ? t('markUnread') : t('markRead')}</span>
        </Button>
      </div>

      <h2
        ref={titleRef}
        tabIndex={-1}
        className='mt-4 text-xl font-semibold leading-snug tracking-tight break-words focus:outline-none'
      >
        {detail.title}
      </h2>

      <div className='mt-2 flex flex-wrap items-center gap-2 text-xs text-muted-foreground'>
        <span>{getSourceLabel(detail.source)}</span>
        <span aria-hidden='true'>·</span>
        <time className='font-mono tabular-nums'>
          {formatDateTime(detail.created_at)}
        </time>
      </div>

      <div className='mt-5 border-t border-dashed pt-5'>
        <p className='whitespace-pre-line break-words text-sm leading-7 text-foreground/95'>
          {detail.content}
        </p>
      </div>

      {hasSafeLink ? (
        <div className='mt-6'>
          <Button asChild size='sm' data-testid='inbox-detail-link'>
            <Link href={detail.link}>
              <span>{detail.link_text || t('openTarget')}</span>
              <ArrowUpRight className='size-4' aria-hidden='true' />
            </Link>
          </Button>
        </div>
      ) : null}
    </article>
  );
}
