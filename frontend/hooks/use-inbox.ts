// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useCallback } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { InboxService, type InboxPriority } from '@/lib/services/inbox';

export const INBOX_SUMMARY_QUERY_KEY = ['admin', 'inbox', 'summary'] as const;
export const INBOX_MESSAGES_QUERY_KEY = ['admin', 'inbox', 'messages'] as const;
export const INBOX_DETAIL_QUERY_KEY = ['admin', 'inbox', 'detail'] as const;

export const INBOX_PRIORITIES: readonly InboxPriority[] = [
  'P0',
  'P1',
  'P2',
  'P3',
];

export const INBOX_PRIORITY_RANK: Record<InboxPriority, number> = {
  P0: 0,
  P1: 1,
  P2: 2,
  P3: 3,
};

const KNOWN_SOURCES = new Set([
  'node_connection',
  'node_health',
  'task_execution',
  'node_observability',
  'service_availability',
]);

/**
 * Shared unread summary query with 30s foreground polling.
 * Preserves the previous unread count across transient network errors.
 */
export function useInboxSummary(enabled: boolean) {
  return useQuery({
    queryKey: INBOX_SUMMARY_QUERY_KEY,
    queryFn: () => InboxService.getSummary(),
    enabled,
    refetchInterval: 30_000,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
    placeholderData: keepPreviousData,
  });
}

/**
 * Allows only safe relative internal paths starting with a single slash.
 */
export function isSafeInternalLink(link?: string | null): link is string {
  if (!link) return false;
  const trimmed = link.trim();
  if (!trimmed.startsWith('/') || trimmed.startsWith('//')) return false;
  if (/[\s\\\r\n\t]/.test(trimmed) || trimmed.includes('://')) return false;
  return true;
}

/**
 * Resolves display names for known inbox sources while falling back to the raw identifier.
 */
export function useInboxSourceLabel() {
  const t = useTranslations('admin.inbox.sources');
  return useCallback(
    (source: string) => {
      if (KNOWN_SOURCES.has(source)) {
        return t(source);
      }
      return source;
    },
    [t],
  );
}
