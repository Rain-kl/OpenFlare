// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  type KeyboardEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from 'react';
import Link from 'next/link';
import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import {
  CheckCheck,
  ChevronLeft,
  ChevronRight,
  Inbox,
  Settings2,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorInline,
  InboxPriorityBadge,
  LoadingState,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  INBOX_DETAIL_QUERY_KEY,
  INBOX_MESSAGES_QUERY_KEY,
  INBOX_PRIORITIES,
  INBOX_SUMMARY_QUERY_KEY,
  useInboxSourceLabel,
  useInboxSummary,
} from '@/hooks/use-inbox';
import { InboxService, type InboxPriority } from '@/lib/services/inbox';
import { cn, formatDateTime, getErrorMessage } from '@/lib/utils';

import { InboxDetailPanel } from './inbox-detail-panel';

const PAGE_SIZE = 20;

export function InboxWorkspace() {
  const t = useTranslations('admin.inbox');
  const common = useTranslations('common');
  const router = useRouter();
  const pathname = usePathname();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const getSourceLabel = useInboxSourceLabel();

  const initialIdRaw = Number(searchParams.get('id'));
  const initialId =
    Number.isSafeInteger(initialIdRaw) && initialIdRaw > 0
      ? initialIdRaw
      : null;

  const [unreadOnly, setUnreadOnly] = useState(false);
  const [priority, setPriority] = useState<string>('all');
  const [source, setSource] = useState<string>('all');
  const [page, setPage] = useState(1);
  const [selectedId, setSelectedId] = useState<number | null>(initialId);
  const [mobileDetailOpen, setMobileDetailOpen] = useState(initialId !== null);

  const listRef = useRef<HTMLDivElement>(null);
  const savedScrollTopRef = useRef(0);

  useEffect(() => {
    if (initialId !== null) {
      setSelectedId(initialId);
      setMobileDetailOpen(true);
    }
  }, [initialId]);

  const summaryQuery = useInboxSummary(true);
  const listQuery = useQuery({
    queryKey: [
      ...INBOX_MESSAGES_QUERY_KEY,
      'list',
      unreadOnly,
      priority,
      source,
      page,
    ],
    queryFn: () =>
      InboxService.listMessages({
        unread: unreadOnly || undefined,
        priority: priority === 'all' ? undefined : (priority as InboxPriority),
        source: source === 'all' ? undefined : source,
        page,
        page_size: PAGE_SIZE,
      }),
    placeholderData: keepPreviousData,
  });

  const unreadCount = summaryQuery.data?.unread_count ?? 0;
  const rows = listQuery.data?.results ?? [];
  const total = listQuery.data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const sources = listQuery.data?.sources ?? [];
  const maxMessageId =
    listQuery.data?.max_message_id ?? summaryQuery.data?.latest_message_id ?? 0;

  useEffect(() => {
    if (!listQuery.isPlaceholderData && listQuery.data && page > totalPages) {
      setPage(totalPages);
    }
  }, [listQuery.isPlaceholderData, listQuery.data, page, totalPages]);

  const hasScopeFilter = priority !== 'all' || source !== 'all';
  const hasAnyFilter = hasScopeFilter || unreadOnly;
  const isInboxTrulyEmpty = !hasAnyFilter && !listQuery.isError && total === 0;
  const canBatchRead =
    !listQuery.isError &&
    !summaryQuery.isError &&
    maxMessageId > 0 &&
    unreadCount > 0 &&
    (!hasScopeFilter || rows.some((r) => !r.read) || total > rows.length);

  const batchReadMutation = useMutation({
    mutationFn: () =>
      InboxService.markReadBatch({
        priority: priority === 'all' ? undefined : (priority as InboxPriority),
        source: source === 'all' ? undefined : source,
        max_message_id: maxMessageId,
      }),
    onSuccess: (res) => {
      toast.success(t('markedReadCount', { count: res.updated }));
      queryClient.invalidateQueries({ queryKey: INBOX_SUMMARY_QUERY_KEY });
      queryClient.invalidateQueries({ queryKey: INBOX_MESSAGES_QUERY_KEY });
      queryClient.invalidateQueries({ queryKey: INBOX_DETAIL_QUERY_KEY });
    },
    onError: (err: unknown) => {
      toast.error(getErrorMessage(err, t('operationFailed')));
    },
  });

  const handleBack = useCallback(() => {
    setMobileDetailOpen(false);
    setSelectedId(null);
    if (searchParams.has('id')) {
      const next = new URLSearchParams(searchParams.toString());
      next.delete('id');
      const qs = next.toString();
      router.replace(qs ? `${pathname}?${qs}` : pathname, { scroll: false });
    }
    requestAnimationFrame(() => {
      if (listRef.current) {
        listRef.current.scrollTop = savedScrollTopRef.current;
      }
    });
  }, [pathname, router, searchParams]);

  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented) return;
      if (event.key === 'Escape' && mobileDetailOpen) {
        handleBack();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [mobileDetailOpen, handleBack]);

  const handleSelectMessage = (id: number) => {
    if (listRef.current) {
      savedScrollTopRef.current = listRef.current.scrollTop;
    }
    setSelectedId(id);
    setMobileDetailOpen(true);
    const next = new URLSearchParams(searchParams.toString());
    next.set('id', String(id));
    router.replace(`${pathname}?${next.toString()}`, { scroll: false });
  };

  const handleClearFilters = () => {
    setUnreadOnly(false);
    setPriority('all');
    setSource('all');
    setPage(1);
  };

  const handleRowKeyDown = (
    event: KeyboardEvent<HTMLButtonElement>,
    index: number,
  ) => {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    event.preventDefault();
    const targetIndex = event.key === 'ArrowDown' ? index + 1 : index - 1;
    if (targetIndex < 0 || targetIndex >= rows.length) return;
    const nextButton = listRef.current?.querySelector<HTMLButtonElement>(
      `[data-inbox-row-index="${targetIndex}"]`,
    );
    nextButton?.focus();
  };

  return (
    <PageContainer fillViewport className='gap-4'>
      <PageHeader
        icon={Inbox}
        title={t('pageTitle')}
        badge={
          <Badge variant='info' className='font-mono text-xs tabular-nums'>
            {t('unreadBadge', { count: unreadCount })}
          </Badge>
        }
        actions={
          <>
            <Button asChild variant='ghost' size='sm' className='gap-1.5'>
              <Link href='/admin/push?tab=inbox-forwarding'>
                <Settings2 className='size-4' aria-hidden='true' />
                <span>{t('forwardingSettings')}</span>
              </Link>
            </Button>
            <Button
              type='button'
              variant='dashed'
              size='sm'
              data-testid='inbox-batch-read-button'
              disabled={!canBatchRead || batchReadMutation.isPending}
              onClick={() => batchReadMutation.mutate()}
              className='gap-1.5'
            >
              <CheckCheck className='size-4' aria-hidden='true' />
              <span>
                {hasScopeFilter ? t('markFilteredRead') : t('markAllRead')}
              </span>
            </Button>
          </>
        }
      />

      <div className='grid min-h-[520px] flex-1 grid-cols-1 overflow-hidden rounded-xl border border-dashed md:grid-cols-[minmax(360px,39%)_minmax(0,1fr)]'>
        <section
          aria-label={t('listLabel')}
          className={cn(
            'flex min-h-0 min-w-0 flex-col border-dashed md:border-r',
            mobileDetailOpen && 'hidden md:flex',
          )}
        >
          <div className='flex flex-wrap items-center justify-between gap-2 border-b border-dashed px-3.5 py-2.5'>
            <div className='inline-flex items-center gap-0.5 rounded-lg bg-muted p-0.5'>
              <Button
                type='button'
                variant={!unreadOnly ? 'secondary' : 'ghost'}
                size='xs'
                data-testid='inbox-filter-all'
                aria-pressed={!unreadOnly}
                onClick={() => {
                  setUnreadOnly(false);
                  setPage(1);
                }}
                className={cn(
                  'h-7 px-2.5 text-xs',
                  !unreadOnly
                    ? 'bg-background text-foreground'
                    : 'text-muted-foreground',
                )}
              >
                {t('filterAll')}
              </Button>
              <Button
                type='button'
                variant={unreadOnly ? 'secondary' : 'ghost'}
                size='xs'
                data-testid='inbox-filter-unread'
                aria-pressed={unreadOnly}
                onClick={() => {
                  setUnreadOnly(true);
                  setPage(1);
                }}
                className={cn(
                  'h-7 px-2.5 text-xs',
                  unreadOnly
                    ? 'bg-background text-foreground'
                    : 'text-muted-foreground',
                )}
              >
                {t('filterUnread')}
              </Button>
            </div>

            <div className='flex flex-wrap items-center gap-1.5'>
              <Select
                value={priority}
                onValueChange={(value) => {
                  setPriority(value);
                  setPage(1);
                }}
              >
                <SelectTrigger
                  data-testid='inbox-filter-priority'
                  aria-label={t('filterPriority')}
                  className='h-8 w-[118px] text-xs'
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='all' className='text-xs'>
                    {t('allPriorities')}
                  </SelectItem>
                  {INBOX_PRIORITIES.map((p) => (
                    <SelectItem key={p} value={p} className='text-xs'>
                      {p} {t(`priorities.${p}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>

              <Select
                value={source}
                onValueChange={(value) => {
                  setSource(value);
                  setPage(1);
                }}
              >
                <SelectTrigger
                  data-testid='inbox-filter-source'
                  aria-label={t('filterSource')}
                  className='h-8 w-[132px] text-xs'
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='all' className='text-xs'>
                    {t('allSources')}
                  </SelectItem>
                  {sources.map((item) => (
                    <SelectItem key={item} value={item} className='text-xs'>
                      {getSourceLabel(item)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div ref={listRef} className='min-h-0 flex-1 overflow-y-auto'>
            {listQuery.isLoading && rows.length === 0 ? (
              <LoadingState
                icon={Inbox}
                iconSize='sm'
                description={t('loadingList')}
                className='py-14'
              />
            ) : listQuery.isError ? (
              <div className='p-6'>
                <ErrorInline
                  message={t('loadError')}
                  onRetry={() => {
                    void listQuery.refetch();
                    void summaryQuery.refetch();
                  }}
                />
              </div>
            ) : isInboxTrulyEmpty ? (
              <div
                data-testid='inbox-empty-state'
                className='flex flex-col items-center justify-center gap-2 px-6 py-16 text-center text-muted-foreground'
              >
                <Inbox className='size-7' aria-hidden='true' />
                <p className='text-sm'>{t('emptyInbox')}</p>
              </div>
            ) : rows.length === 0 ? (
              <div
                data-testid='inbox-filtered-empty-state'
                className='flex flex-col items-center justify-center gap-3 px-6 py-16 text-center text-muted-foreground'
              >
                <Inbox className='size-7' aria-hidden='true' />
                <p className='text-sm'>
                  {unreadOnly && !hasScopeFilter
                    ? t('emptyUnread')
                    : t('emptyFiltered')}
                </p>
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  data-testid='inbox-clear-filters'
                  onClick={handleClearFilters}
                  className='text-primary'
                >
                  {t('clearFilters')}
                </Button>
              </div>
            ) : (
              <div className='divide-y divide-dashed'>
                {rows.map((item, idx) => {
                  const selected = item.id === selectedId;
                  return (
                    <button
                      key={item.id}
                      type='button'
                      data-testid={`inbox-row-${item.id}`}
                      data-inbox-row-index={idx}
                      aria-current={selected ? 'true' : undefined}
                      onClick={() => handleSelectMessage(item.id)}
                      onKeyDown={(e) => handleRowKeyDown(e, idx)}
                      className={cn(
                        'relative flex w-full flex-col gap-1.5 px-4 py-3.5 pl-6 text-left transition-colors hover:bg-muted/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring',
                        selected && 'bg-primary/5',
                      )}
                    >
                      {selected ? (
                        <span
                          aria-hidden='true'
                          className='absolute inset-y-0 left-0 w-[3px] bg-primary'
                        />
                      ) : null}
                      {!item.read ? (
                        <span
                          aria-hidden='true'
                          className='absolute top-[22px] left-2.5 size-1.5 rounded-full bg-primary'
                        />
                      ) : null}
                      <div className='flex items-center justify-between gap-2'>
                        <div className='flex min-w-0 items-center gap-2'>
                          <InboxPriorityBadge
                            priority={item.priority}
                            className='px-1.5 py-0 text-[10px]'
                          />
                          <span
                            className={cn(
                              'truncate text-sm',
                              item.read ? 'font-normal' : 'font-semibold',
                            )}
                          >
                            {item.title}
                          </span>
                        </div>
                        <time className='shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums'>
                          {formatDateTime(item.created_at)}
                        </time>
                      </div>
                      <p className='truncate text-xs text-muted-foreground'>
                        {getSourceLabel(item.source)} · {item.content}
                      </p>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          {totalPages > 1 ? (
            <div className='flex items-center justify-between border-t border-dashed px-3.5 py-2 text-xs text-muted-foreground'>
              <span className='font-mono tabular-nums'>
                {page} / {totalPages}
              </span>
              <div className='flex items-center gap-1'>
                <Button
                  type='button'
                  variant='ghost'
                  size='icon'
                  className='size-7'
                  aria-label={common('previous')}
                  disabled={page <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                >
                  <ChevronLeft className='size-4' aria-hidden='true' />
                </Button>
                <Button
                  type='button'
                  variant='ghost'
                  size='icon'
                  className='size-7'
                  aria-label={common('next')}
                  disabled={page >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                >
                  <ChevronRight className='size-4' aria-hidden='true' />
                </Button>
              </div>
            </div>
          ) : null}
        </section>

        <section
          aria-label={t('detailLabel')}
          className={cn(
            'min-h-0 min-w-0',
            !mobileDetailOpen && 'hidden md:block',
          )}
        >
          <InboxDetailPanel messageId={selectedId} onBack={handleBack} />
        </section>
      </div>
    </PageContainer>
  );
}
