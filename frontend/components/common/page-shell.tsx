import type { ReactNode } from 'react';
import type { LucideIcon } from 'lucide-react';

import { cn } from '@/lib/utils';

export interface PageContainerProps {
  children: ReactNode;
  compact?: boolean;
  fillViewport?: boolean;
  className?: string;
}

/**
 * Full-width page root container following OpenFlare layout spacing rules.
 */
export function PageContainer({
  children,
  compact = false,
  fillViewport = false,
  className,
}: PageContainerProps) {
  return (
    <div
      data-viewport-page={fillViewport || undefined}
      className={cn(
        'flex w-full flex-col gap-6 px-1',
        compact ? 'py-4' : 'py-6',
        fillViewport && 'h-full min-h-0',
        className,
      )}
    >
      {children}
    </div>
  );
}

export interface PageHeaderProps {
  icon?: LucideIcon;
  title: ReactNode;
  description?: ReactNode;
  badge?: ReactNode;
  actions?: ReactNode;
  className?: string;
}

/**
 * Standard OpenFlare page title row with bare Lucide primary icon and h1.
 */
export function PageHeader({
  icon: Icon,
  title,
  description,
  badge,
  actions,
  className,
}: PageHeaderProps) {
  return (
    <div
      className={cn(
        'flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between',
        className,
      )}
    >
      <div className='flex min-w-0 items-center gap-2'>
        {Icon ? (
          <Icon className='size-5 shrink-0 text-primary' aria-hidden='true' />
        ) : null}
        <div className='min-w-0 flex-1'>
          <div className='flex flex-wrap items-center gap-2'>
            <h1 className='truncate text-2xl font-semibold tracking-tight'>
              {title}
            </h1>
            {badge}
          </div>
          {description ? (
            <p className='mt-1 text-xs text-muted-foreground'>{description}</p>
          ) : null}
        </div>
      </div>
      {actions ? (
        <div className='flex shrink-0 flex-wrap items-center gap-2'>
          {actions}
        </div>
      ) : null}
    </div>
  );
}
