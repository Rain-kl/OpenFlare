import type { ComponentType } from 'react';
import { AlertCircle, FileTextIcon } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';

export interface LoadingStateProps {
  title?: string;
  description?: string;
  icon?: ComponentType<{ className?: string }>;
  iconSize?: 'sm' | 'md' | 'lg';
  bordered?: boolean;
  className?: string;
}

const LOADING_ICON_BOX_SIZES = {
  sm: 'size-8',
  md: 'size-10',
  lg: 'size-14',
} as const;

const LOADING_ICON_INNER_SIZES = {
  sm: 'size-4',
  md: 'size-5',
  lg: 'size-7',
} as const;

/**
 * Unified loading placeholder state.
 */
export function LoadingState({
  title,
  description,
  icon: Icon = FileTextIcon,
  iconSize = 'md',
  bordered = false,
  className,
}: LoadingStateProps) {
  const rt = useTranslations('runtime');
  const resolvedTitle = title ?? rt('loading_d04fcbda');
  const resolvedDescription = description ?? rt('fetching_data_9ac5e428');

  return (
    <div
      className={cn(
        'flex flex-col items-center justify-center gap-2 py-12 text-center',
        bordered && 'rounded-xl border border-dashed bg-muted/20 px-6',
        className,
      )}
    >
      <div
        className={cn(
          'flex animate-pulse items-center justify-center rounded-full bg-muted',
          LOADING_ICON_BOX_SIZES[iconSize],
        )}
      >
        <Icon
          aria-hidden='true'
          className={cn(
            'text-muted-foreground',
            LOADING_ICON_INNER_SIZES[iconSize],
          )}
        />
      </div>
      {resolvedTitle ? (
        <p className='animate-pulse text-sm font-medium text-foreground'>
          {resolvedTitle}
        </p>
      ) : null}
      {resolvedDescription ? (
        <p className='max-w-md animate-pulse text-xs text-muted-foreground'>
          {resolvedDescription}
        </p>
      ) : null}
    </div>
  );
}

export function LoadingStateWithBorder(props: LoadingStateProps) {
  return <LoadingState bordered {...props} />;
}

export interface ErrorDisplayProps {
  title?: string;
  message?: string;
  error?: Error | null;
  onRetry?: () => void;
  retryText?: string;
  icon?: ComponentType<{ className?: string }>;
  className?: string;
  showStack?: boolean;
}

/**
 * Unified full-area error display with optional retry and dev-only stack inspection.
 */
export function ErrorDisplay({
  title,
  message,
  error,
  onRetry,
  retryText,
  icon: Icon = AlertCircle,
  className,
  showStack = false,
}: ErrorDisplayProps) {
  const rt = useTranslations('runtime');
  const resolvedTitle = title ?? rt('load_failed_d1d04482');
  const resolvedRetryText = retryText ?? rt('retry_b8784c8d');
  const errorMessage =
    message ||
    error?.message ||
    rt('an_unknown_error_occurred_please_try_again_79a9f98a');

  return (
    <div
      className={cn(
        'flex flex-col items-center justify-center gap-3 py-12 text-center',
        className,
      )}
    >
      <div className='flex size-12 items-center justify-center rounded-full bg-destructive/10'>
        <Icon aria-hidden='true' className='size-6 text-destructive' />
      </div>

      <p className='text-lg font-semibold'>{resolvedTitle}</p>

      <p className='max-w-md text-sm text-muted-foreground'>{errorMessage}</p>

      {onRetry ? (
        <Button type='button' onClick={onRetry} variant='dashed' size='sm'>
          {resolvedRetryText}
        </Button>
      ) : null}

      {showStack && error?.stack && process.env.NODE_ENV === 'development' ? (
        <details className='mt-4 w-full max-w-2xl text-left'>
          <summary className='cursor-pointer text-xs text-muted-foreground hover:text-foreground'>
            {rt('view_error_details_9e7e4e37')}
          </summary>
          <pre className='mt-2 overflow-auto rounded-lg border border-dashed bg-muted p-4 text-xs'>
            {error.stack}
          </pre>
        </details>
      ) : null}
    </div>
  );
}

/**
 * Compact inline error alert with optional retry button.
 */
export function ErrorInline({
  message,
  error,
  onRetry,
  className,
}: Omit<ErrorDisplayProps, 'title' | 'icon' | 'showStack'>) {
  const rt = useTranslations('runtime');
  const errorMessage =
    message || error?.message || rt('unknown_error_e83a8ca8');

  return (
    <div
      role='alert'
      className={cn(
        'flex items-center gap-2 text-xs text-destructive',
        className,
      )}
    >
      <AlertCircle aria-hidden='true' className='size-3.5 shrink-0' />
      <span className='flex-1'>{errorMessage}</span>
      {onRetry ? (
        <Button type='button' onClick={onRetry} variant='secondary' size='xs'>
          {rt('retry_b8784c8d')}
        </Button>
      ) : null}
    </div>
  );
}

export function ErrorPage(props: ErrorDisplayProps) {
  return (
    <div className='flex min-h-[calc(100vh-8rem)] items-center justify-center'>
      <ErrorDisplay
        {...props}
        showStack={props.showStack ?? process.env.NODE_ENV === 'development'}
      />
    </div>
  );
}
