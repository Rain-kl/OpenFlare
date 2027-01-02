// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { memo, useState } from 'react';
import { useRouter } from 'next/navigation';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Bell, CheckCheck, ChevronRight, Inbox } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorInline,
  InboxPriorityBadge,
  LoadingState,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useNotificationSettings } from '@/contexts/notification-settings-context';
import { useUser } from '@/contexts/user-context';
import {
  INBOX_DETAIL_QUERY_KEY,
  INBOX_MESSAGES_QUERY_KEY,
  INBOX_SUMMARY_QUERY_KEY,
  useInboxSourceLabel,
  useInboxSummary,
} from '@/hooks/use-inbox';
import { InboxService } from '@/lib/services/inbox';
import { cn, formatDateTime, getErrorMessage } from '@/lib/utils';

export interface InboxBellProps {
  testIdPrefix?: string;
}

export const InboxBell = memo(function InboxBell({
  testIdPrefix = 'inbox-bell',
}: InboxBellProps) {
  const { user } = useUser();
  const { showBell, isMounted } = useNotificationSettings();
  const router = useRouter();
  const queryClient = useQueryClient();
  const t = useTranslations('layout.header');
  const ti = useTranslations('admin.inbox');
  const getSourceLabel = useInboxSourceLabel();
  const [open, setOpen] = useState(false);

  const enabled = isMounted && showBell && Boolean(user?.is_admin);
  const summaryQuery = useInboxSummary(enabled);

  const recentQuery = useQuery({
    queryKey: [...INBOX_MESSAGES_QUERY_KEY, 'bell'],
    queryFn: () => InboxService.listMessages({ page: 1, page_size: 5 }),
    enabled: enabled && open,
    staleTime: 0,
  });

  const unreadCount = summaryQuery.data?.unread_count ?? 0;
  const maxMessageId =
    recentQuery.data?.max_message_id ??
    summaryQuery.data?.latest_message_id ??
    0;

  const markAllMutation = useMutation({
    mutationFn: () =>
      InboxService.markReadBatch({ max_message_id: maxMessageId }),
    onSuccess: (res) => {
      toast.success(ti('markedReadCount', { count: res.updated }));
      queryClient.invalidateQueries({ queryKey: INBOX_SUMMARY_QUERY_KEY });
      queryClient.invalidateQueries({ queryKey: INBOX_MESSAGES_QUERY_KEY });
      queryClient.invalidateQueries({ queryKey: INBOX_DETAIL_QUERY_KEY });
    },
    onError: (err: unknown) => {
      toast.error(getErrorMessage(err, ti('operationFailed')));
    },
  });

  if (!enabled) return null;

  const bellLabel = t('inboxBellLabel', { count: unreadCount });
  const hasError = summaryQuery.isError || recentQuery.isError;
  const items = recentQuery.data?.results ?? [];

  const handleOpenChange = (nextOpen: boolean) => {
    setOpen(nextOpen);
    if (nextOpen) {
      void summaryQuery.refetch();
    }
  };

  const handleRetry = () => {
    void summaryQuery.refetch();
    void recentQuery.refetch();
  };

  const handleViewMessage = (id: number) => {
    setOpen(false);
    router.push(`/admin/inbox?id=${id}`);
  };

  const handleViewAll = () => {
    setOpen(false);
    router.push('/admin/inbox');
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          data-testid={`${testIdPrefix}-button`}
          aria-label={bellLabel}
          title={bellLabel}
          className='relative size-9 text-muted-foreground hover:text-foreground'
        >
          <Bell className='size-[18px]' aria-hidden='true' />
          {unreadCount > 0 ? (
            <span
              data-testid={`${testIdPrefix}-dot`}
              aria-hidden='true'
              className='absolute top-1.5 right-1.5 size-2 rounded-full bg-destructive ring-2 ring-background'
            />
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align='end'
        sideOffset={8}
        data-testid={`${testIdPrefix}-popover`}
        className='w-[min(406px,calc(100vw-28px))] overflow-hidden p-0'
      >
        <div className='flex items-center justify-between gap-2 border-b border-dashed px-4 py-3'>
          <div className='flex min-w-0 items-center gap-2'>
            <span className='text-sm font-semibold'>{ti('pageTitle')}</span>
            <Badge
              variant='info'
              className='font-mono text-[11px] tabular-nums'
            >
              {ti('unreadBadge', { count: unreadCount })}
            </Badge>
          </div>
          <Button
            type='button'
            variant='ghost'
            size='xs'
            data-testid={`${testIdPrefix}-read-all`}
            disabled={
              unreadCount === 0 ||
              maxMessageId === 0 ||
              hasError ||
              markAllMutation.isPending
            }
            onClick={() => markAllMutation.mutate()}
            className='gap-1 text-xs text-muted-foreground hover:text-foreground'
          >
            <CheckCheck className='size-3.5' aria-hidden='true' />
            <span>{ti('markAllRead')}</span>
          </Button>
        </div>

        <div className='max-h-[380px] overflow-y-auto'>
          {recentQuery.isLoading && items.length === 0 ? (
            <LoadingState
              icon={Inbox}
              iconSize='sm'
              description={ti('loadingList')}
              className='py-8'
            />
          ) : hasError ? (
            <div className='px-4 py-6'>
              <ErrorInline message={ti('loadError')} onRetry={handleRetry} />
            </div>
          ) : items.length === 0 ? (
            <div className='flex flex-col items-center justify-center gap-2 px-4 py-8 text-center text-muted-foreground'>
              <Inbox className='size-6' aria-hidden='true' />
              <p className='text-xs'>{ti('emptyInbox')}</p>
            </div>
          ) : (
            <div className='divide-y divide-dashed'>
              {items.map((item) => (
                <button
                  key={item.id}
                  type='button'
                  data-testid={`${testIdPrefix}-item-${item.id}`}
                  onClick={() => handleViewMessage(item.id)}
                  className={cn(
                    'relative flex w-full flex-col gap-1 px-4 py-3 pl-6 text-left transition-colors hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring',
                  )}
                >
                  {!item.read ? (
                    <span
                      aria-hidden='true'
                      className='absolute top-[19px] left-2.5 size-1.5 rounded-full bg-primary'
                    />
                  ) : null}
                  <div className='flex items-center justify-between gap-2'>
                    <div className='flex min-w-0 items-center gap-1.5'>
                      <InboxPriorityBadge
                        priority={item.priority}
                        className='px-1.5 py-0 text-[10px]'
                      />
                      <span
                        className={cn(
                          'truncate text-xs',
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
              ))}
            </div>
          )}
        </div>

        <div className='border-t border-dashed'>
          <Button
            type='button'
            variant='ghost'
            data-testid={`${testIdPrefix}-view-all`}
            onClick={handleViewAll}
            className='h-10 w-full gap-1 rounded-none text-xs font-medium text-primary hover:bg-primary/5 hover:text-primary'
          >
            <span>{ti('viewAll')}</span>
            <ChevronRight className='size-3.5' aria-hidden='true' />
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
});
