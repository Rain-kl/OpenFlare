import type { ComponentProps, ReactNode } from 'react';
import type { LucideIcon } from 'lucide-react';

import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';

export type StatusTone =
  | 'success'
  | 'warning'
  | 'info'
  | 'destructive'
  | 'neutral';

const TONE_TO_VARIANT: Record<
  StatusTone,
  ComponentProps<typeof Badge>['variant']
> = {
  success: 'success',
  warning: 'warning',
  info: 'info',
  destructive: 'destructive',
  neutral: 'neutral',
};

const DOT_CLASS_MAP: Record<StatusTone, string> = {
  success: 'bg-success',
  warning: 'bg-warning',
  info: 'bg-info',
  destructive: 'bg-destructive',
  neutral: 'bg-muted-foreground',
};

export interface StatusBadgeProps {
  tone?: StatusTone;
  dot?: boolean;
  pulse?: boolean;
  icon?: LucideIcon;
  children: ReactNode;
  className?: string;
}

/**
 * Semantic status pill badge driven by theme tokens instead of per-page colors.
 */
export function StatusBadge({
  tone = 'neutral',
  dot = false,
  pulse = false,
  icon: Icon,
  children,
  className,
}: StatusBadgeProps) {
  const variant = tone === 'destructive' ? 'outline' : TONE_TO_VARIANT[tone];
  const destructiveOutline =
    tone === 'destructive'
      ? 'border-destructive/25 bg-destructive/10 text-destructive'
      : undefined;

  return (
    <Badge
      variant={variant}
      className={cn('text-[11px] font-medium', destructiveOutline, className)}
    >
      {dot ? (
        <span
          aria-hidden='true'
          className={cn(
            'size-1.5 shrink-0 rounded-full',
            DOT_CLASS_MAP[tone],
            pulse && 'animate-pulse',
          )}
        />
      ) : null}
      {Icon ? <Icon className='size-3 shrink-0' aria-hidden='true' /> : null}
      {children}
    </Badge>
  );
}
