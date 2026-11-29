'use client';

import type { ComponentProps } from 'react';
import { Search, X } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';

export interface SearchInputProps
  extends Omit<ComponentProps<typeof Input>, 'value' | 'onChange'> {
  value: string;
  onValueChange: (value: string) => void;
  onClear?: () => void;
  clearLabel?: string;
  containerClassName?: string;
}

/**
 * Unified dashed search input with leading search icon and optional clear button.
 */
export function SearchInput({
  value,
  onValueChange,
  onClear,
  clearLabel,
  placeholder,
  containerClassName,
  className,
  disabled,
  ...props
}: SearchInputProps) {
  const t = useTranslations('common');
  const showClear = value.length > 0 && !disabled;

  return (
    <div className={cn('relative w-full sm:w-64', containerClassName)}>
      <Search
        aria-hidden='true'
        className='pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground'
      />
      <Input
        value={value}
        disabled={disabled}
        placeholder={placeholder ?? t('search')}
        onChange={(event) => onValueChange(event.target.value)}
        className={cn(
          'border-dashed bg-background pl-8',
          showClear && 'pr-8',
          className,
        )}
        {...props}
      />
      {showClear ? (
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={clearLabel ?? t('close')}
          onClick={() => {
            onValueChange('');
            onClear?.();
          }}
          className='absolute top-1/2 right-1 size-6 -translate-y-1/2 text-muted-foreground hover:text-foreground'
        >
          <X className='size-3' aria-hidden='true' />
        </Button>
      ) : null}
    </div>
  );
}
