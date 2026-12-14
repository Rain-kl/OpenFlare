'use client';

import { Slot } from '@radix-ui/react-slot';
import { Eye, EyeOff } from 'lucide-react';
import { useTranslations } from 'next-intl';
import type { ComponentProps, HTMLAttributes, ReactNode } from 'react';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useSensitiveVisibility } from '@/contexts/sensitive-visibility-context';
import { cn } from '@/lib/utils';

function isEmptySensitiveContent(children: ReactNode): boolean {
  if (
    children === null ||
    children === undefined ||
    typeof children === 'boolean'
  ) {
    return true;
  }
  if (typeof children === 'string') {
    return children.trim() === '';
  }
  if (Array.isArray(children)) {
    return children.length === 0 || children.every(isEmptySensitiveContent);
  }
  return false;
}

export interface SensitiveProps extends HTMLAttributes<HTMLSpanElement> {
  children?: ReactNode;
  /** Unblurred placeholder rendered when children are empty or whitespace-only. */
  fallback?: ReactNode;
  /** Merge sensitive blur classes and attributes directly onto the child element. */
  asChild?: boolean;
  /** Tooltip title shown only while sensitive fields are revealed. */
  title?: string;
}

/**
 * Declaratively blurs sensitive values (e.g. infrastructure IPs and deploy keys)
 * until the user toggles the global header visibility switch.
 */
export function Sensitive({
  children,
  fallback,
  asChild = false,
  className,
  title,
  ...props
}: SensitiveProps) {
  const { revealed } = useSensitiveVisibility();

  if (!asChild && isEmptySensitiveContent(children)) {
    return fallback ?? null;
  }

  const Comp = asChild ? Slot : 'span';

  return (
    <Comp
      data-slot='sensitive'
      data-sensitive-hidden={revealed ? 'false' : 'true'}
      title={revealed ? title : undefined}
      className={cn(
        'transition-[filter] duration-150',
        !revealed && 'blur-xs select-none',
        className,
      )}
      {...props}
    >
      {children}
    </Comp>
  );
}

export interface SensitiveVisibilityToggleProps
  extends Omit<ComponentProps<typeof Button>, 'children'> {
  tooltipSide?: ComponentProps<typeof TooltipContent>['side'];
}

/**
 * Global header icon button controlling visibility of all <Sensitive> fields.
 */
export function SensitiveVisibilityToggle({
  className,
  tooltipSide = 'bottom',
  onClick,
  ...props
}: SensitiveVisibilityToggleProps) {
  const t = useTranslations('layout.header');
  const { revealed, toggleRevealed } = useSensitiveVisibility();
  const tooltipText = revealed
    ? t('sensitiveVisibleTooltip')
    : t('sensitiveHiddenTooltip');

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          aria-label={t('toggleSensitiveVisibility')}
          aria-pressed={revealed}
          className={cn(
            'size-9 text-muted-foreground hover:text-foreground',
            revealed &&
              'bg-primary/10 text-primary hover:bg-primary/15 hover:text-primary',
            className,
          )}
          onClick={(event) => {
            toggleRevealed();
            onClick?.(event);
          }}
          {...props}
        >
          {revealed ? (
            <Eye className='size-[18px]' aria-hidden='true' />
          ) : (
            <EyeOff className='size-[18px]' aria-hidden='true' />
          )}
        </Button>
      </TooltipTrigger>
      <TooltipContent side={tooltipSide} className='text-xs'>
        {tooltipText}
      </TooltipContent>
    </Tooltip>
  );
}
