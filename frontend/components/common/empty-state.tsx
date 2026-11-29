import type { ComponentType, ReactNode } from 'react';
import { FileTextIcon } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';

export interface EmptyStateProps {
  icon?: ComponentType<{ className?: string }>;
  title?: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  actionText?: string;
  onAction?: () => void;
  iconSize?: 'sm' | 'md' | 'lg';
  compact?: boolean;
  bordered?: boolean;
  className?: string;
}

const ICON_BOX_SIZES = {
  sm: 'size-10',
  md: 'size-12',
  lg: 'size-16',
} as const;

const ICON_INNER_SIZES = {
  sm: 'size-5',
  md: 'size-6',
  lg: 'size-8',
} as const;

/**
 * Unified flat dashed empty state container.
 */
export function EmptyState({
  icon: Icon = FileTextIcon,
  title,
  description,
  action,
  actionText,
  onAction,
  iconSize = 'md',
  compact = false,
  bordered = true,
  className,
}: EmptyStateProps) {
  return (
    <div
      className={cn(
        'flex flex-col items-center justify-center rounded-xl text-center',
        bordered && 'border border-dashed bg-muted/20',
        compact ? 'gap-2 px-4 py-8' : 'gap-3 px-6 py-12',
        className,
      )}
    >
      <div
        className={cn(
          'flex items-center justify-center rounded-full bg-muted',
          ICON_BOX_SIZES[iconSize],
        )}
      >
        <Icon
          aria-hidden='true'
          className={cn('text-muted-foreground', ICON_INNER_SIZES[iconSize])}
        />
      </div>
      <div className='flex flex-col gap-1'>
        {title ? (
          <p className='text-sm font-medium text-foreground'>{title}</p>
        ) : null}
        {description ? (
          <p className='max-w-md text-xs text-muted-foreground'>
            {description}
          </p>
        ) : null}
      </div>
      {action ? <div className='mt-1'>{action}</div> : null}
      {!action && onAction && actionText ? (
        <Button
          type='button'
          onClick={onAction}
          variant='dashed'
          size='sm'
          className='mt-1'
        >
          {actionText}
        </Button>
      ) : null}
    </div>
  );
}

export function EmptyStateWithBorder(props: EmptyStateProps) {
  return <EmptyState bordered {...props} />;
}

export function EmptyInline({
  message,
  icon: Icon = FileTextIcon,
  className,
}: Pick<EmptyStateProps, 'icon' | 'className'> & { message?: string }) {
  const rt = useTranslations('runtime');
  const resolvedMessage = message ?? rt('no_data_497c8569');

  return (
    <div
      className={cn(
        'flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground',
        className,
      )}
    >
      <Icon aria-hidden='true' className='size-4' />
      <span>{resolvedMessage}</span>
    </div>
  );
}
