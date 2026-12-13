import type { ReactNode } from 'react';

import { cn } from '@/lib/utils';

export interface KeyValueItem {
  label: ReactNode;
  value: ReactNode;
  mono?: boolean;
  fullWidth?: boolean;
}

export interface KeyValueGridProps {
  items: KeyValueItem[];
  columns?: 1 | 2 | 3 | 4;
  dashed?: boolean;
  compact?: boolean;
  className?: string;
}

const COLUMN_CLASSES: Record<
  NonNullable<KeyValueGridProps['columns']>,
  string
> = {
  1: 'grid-cols-1',
  2: 'grid-cols-1 sm:grid-cols-2',
  3: 'grid-cols-1 sm:grid-cols-2 lg:grid-cols-3',
  4: 'grid-cols-1 sm:grid-cols-2 lg:grid-cols-4',
};

/**
 * Responsive metadata key-value grid for detail views and drawers.
 */
export function KeyValueGrid({
  items,
  columns = 2,
  dashed = true,
  compact = false,
  className,
}: KeyValueGridProps) {
  return (
    <dl
      className={cn(
        'grid gap-3',
        COLUMN_CLASSES[columns],
        compact && 'gap-x-4 gap-y-1.5',
        className,
      )}
    >
      {items.map((item, index) => (
        <div
          key={index}
          className={cn(
            'flex flex-col gap-1 rounded-lg px-3 py-2.5',
            dashed && 'border border-dashed bg-muted/20',
            compact && 'gap-0 rounded-none border-b border-dashed px-0 py-1',
            item.fullWidth && 'sm:col-span-full',
          )}
        >
          <dt className='text-xs text-muted-foreground'>{item.label}</dt>
          <dd
            className={cn(
              'min-w-0 break-words text-xs font-medium text-foreground',
              item.mono && 'font-mono',
            )}
          >
            {item.value}
          </dd>
        </div>
      ))}
    </dl>
  );
}
