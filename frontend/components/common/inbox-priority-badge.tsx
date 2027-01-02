// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useTranslations } from 'next-intl';

import { Badge } from '@/components/ui/badge';
import type { InboxPriority } from '@/lib/services/inbox';
import { cn } from '@/lib/utils';

const PRIORITY_VARIANT: Record<
  InboxPriority,
  'destructive' | 'warning' | 'info' | 'neutral'
> = {
  P0: 'destructive',
  P1: 'warning',
  P2: 'info',
  P3: 'neutral',
};

export interface InboxPriorityBadgeProps {
  priority: InboxPriority;
  showLabel?: boolean;
  className?: string;
}

export function InboxPriorityBadge({
  priority,
  showLabel = false,
  className,
}: InboxPriorityBadgeProps) {
  const t = useTranslations('admin.inbox.priorities');
  return (
    <Badge
      variant={PRIORITY_VARIANT[priority]}
      className={cn('shrink-0 font-mono text-[11px] font-semibold', className)}
    >
      <span>{priority}</span>
      {showLabel ? (
        <span className='font-sans'>{t(priority)}</span>
      ) : (
        <span className='sr-only'>{t(priority)}</span>
      )}
    </Badge>
  );
}
