import type { ReactNode } from 'react';
import type { LucideIcon } from 'lucide-react';

import { cn } from '@/lib/utils';

export interface EmptyStateProps {
  icon?: LucideIcon;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  compact?: boolean;
  className?: string;
}

/**
 * Unified flat dashed empty state container.
 */
export function EmptyState({
  icon: Icon,
  title,
  description,
  action,
  compact = false,
  className,
}: EmptyStateProps) {
  return (
    <div
      className={cn(
        'flex flex-col items-center justify-center rounded-xl border border-dashed bg-muted/20 text-center',
        compact ? 'gap-2 px-4 py-8' : 'gap-3 px-6 py-12',
        className,
      )}
    >
      {Icon ? (
        <Icon
          aria-hidden='true'
          className={cn(
            'text-muted-foreground/70',
            compact ? 'size-6' : 'size-8',
          )}
        />
      ) : null}
      <div className='flex flex-col gap-1'>
        <p className='text-sm font-medium text-foreground'>{title}</p>
        {description ? (
          <p className='max-w-md text-xs text-muted-foreground'>
            {description}
          </p>
        ) : null}
      </div>
      {action ? <div className='mt-1'>{action}</div> : null}
    </div>
  );
}
