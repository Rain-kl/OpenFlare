'use client';

import { useEffect, useRef, useState } from 'react';
import { CircleHelp, Plus, X } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';

export function CacheHelpButton() {
  const t = useTranslations('proxyRoutes');
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          className='size-7 text-muted-foreground'
          aria-label={t('cacheHelpTitle')}
        >
          <CircleHelp />
        </Button>
      </PopoverTrigger>
      <PopoverContent align='start' className='w-80 flex flex-col gap-3 p-4'>
        <div className='text-sm font-medium'>{t('cacheHelpTitle')}</div>
        <div className='flex flex-col gap-2 text-xs text-muted-foreground leading-relaxed'>
          <p>{t('cacheHelpIntro')}</p>
          <p>
            <span className='font-medium text-foreground'>
              {t('cacheHelpRecommendLabel')}
            </span>
            {t('cacheHelpRecommend')}
          </p>
          <p>
            <span className='font-medium text-foreground'>
              {t('cacheHelpGeneralLabel')}
            </span>
            {t('cacheHelpGeneral')}
          </p>
          <p>
            <span className='font-medium text-foreground'>
              {t('cacheHelpAllGetLabel')}
            </span>
            {t('cacheHelpAllGet')}
          </p>
          <p>
            <span className='font-medium text-foreground'>
              {t('cacheHelpCustomLabel')}
            </span>
            {t('cacheHelpCustom')}
          </p>
        </div>
      </PopoverContent>
    </Popover>
  );
}

interface PathListFieldProps {
  label: string;
  description: string;
  placeholder: string;
  addLabel: string;
  disabled: boolean;
  values: string[];
  error?: string;
  testIdPrefix: string;
  onChange: (next: string[]) => void;
  validate: (value: string) => string | null;
  removeLabel: (path: string) => string;
  onDraftErrorChange?: (hasError: boolean) => void;
}

export function PathListField({
  label,
  description,
  placeholder,
  addLabel,
  disabled,
  values,
  error,
  testIdPrefix,
  onChange,
  validate,
  removeLabel,
  onDraftErrorChange,
}: PathListFieldProps) {
  const [draft, setDraft] = useState('');
  const [draftError, setDraftError] = useState<string | null>(null);
  const onDraftErrorChangeRef = useRef(onDraftErrorChange);

  useEffect(() => {
    onDraftErrorChangeRef.current = onDraftErrorChange;
  });

  useEffect(() => {
    return () => {
      onDraftErrorChangeRef.current?.(false);
    };
  }, []);

  const updateDraftError = (next: string | null) => {
    setDraftError(next);
    onDraftErrorChange?.(next !== null);
  };

  const commitDraft = () => {
    const trimmed = draft.trim();
    if (!trimmed) {
      if (draftError) {
        updateDraftError(null);
      }
      return;
    }
    const validationError = validate(trimmed);
    if (validationError) {
      updateDraftError(validationError);
      return;
    }
    updateDraftError(null);
    if (!values.includes(trimmed)) {
      onChange([...values, trimmed]);
    }
    setDraft('');
  };

  const displayedError = draftError ?? error;

  return (
    <div className='space-y-2'>
      <div className='space-y-1'>
        <div className='text-sm font-medium leading-none'>{label}</div>
        <p className='text-xs text-muted-foreground'>{description}</p>
      </div>
      {values.length > 0 ? (
        <div className='flex flex-wrap items-center gap-2'>
          {values.map((path, index) => (
            <span
              key={path}
              data-testid={`${testIdPrefix}-chip-${index}`}
              className='inline-flex items-center gap-1 rounded-md border border-dashed bg-muted/40 px-2 py-1 font-mono text-xs'
            >
              <span>{path}</span>
              <button
                type='button'
                disabled={disabled}
                data-testid={`${testIdPrefix}-remove-${index}`}
                aria-label={removeLabel(path)}
                onClick={() => onChange(values.filter((item) => item !== path))}
                className='rounded-sm text-muted-foreground transition-colors hover:text-foreground disabled:pointer-events-none disabled:opacity-50'
              >
                <X className='size-3' />
              </button>
            </span>
          ))}
        </div>
      ) : null}
      <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
        <Input
          value={draft}
          disabled={disabled}
          data-testid={`${testIdPrefix}-input`}
          placeholder={placeholder}
          className='font-mono text-xs sm:max-w-xs'
          onChange={(event) => {
            setDraft(event.target.value);
            if (draftError) {
              updateDraftError(null);
            }
          }}
          onBlur={commitDraft}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault();
              commitDraft();
            }
          }}
        />
        <Button
          type='button'
          variant='dashed'
          size='sm'
          disabled={disabled}
          data-testid={`${testIdPrefix}-add`}
          onClick={commitDraft}
        >
          <Plus className='size-3.5' />
          {addLabel}
        </Button>
      </div>
      {displayedError ? (
        <p
          data-testid={`${testIdPrefix}-error`}
          className='text-xs font-medium text-destructive'
        >
          {displayedError}
        </p>
      ) : null}
    </div>
  );
}
