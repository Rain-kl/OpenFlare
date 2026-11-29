import type { ReactNode } from 'react';

import { cn } from '@/lib/utils';

export interface DataTableFrameProps {
  toolbar?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
  frameClassName?: string;
}

/**
 * Flat dashed container framing data tables with optional top toolbar and footer pagination.
 */
export function DataTableFrame({
  toolbar,
  footer,
  children,
  className,
  frameClassName,
}: DataTableFrameProps) {
  return (
    <div className={cn('flex flex-col gap-4', className)}>
      {toolbar ? (
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          {toolbar}
        </div>
      ) : null}
      <div
        className={cn(
          'overflow-hidden rounded-lg border border-dashed bg-background',
          frameClassName,
        )}
      >
        {children}
      </div>
      {footer ? (
        <div className='flex flex-wrap items-center justify-between gap-2'>
          {footer}
        </div>
      ) : null}
    </div>
  );
}
