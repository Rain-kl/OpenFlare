'use client';
import { useState } from 'react';
import { ChevronRight, Search, SlidersHorizontal, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { SearchInput, EmptyInline, ErrorInline } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Sheet,
  SheetTrigger,
  SheetContent,
  SheetTitle,
  SheetHeader,
} from '@/components/ui/sheet';
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectGroup,
  SelectItem,
} from '@/components/ui/select';
import {
  assignClause,
  expression,
  fields,
  parseSearch,
  options,
  validField,
  type Field,
  type Clauses,
} from './request-filters';

type Props = { clauses: Clauses; apply: (next: Clauses) => void };

function Facet({
  field,
  clauses,
  apply,
  compact,
}: Props & { field: Field; compact?: boolean }) {
  const t = useTranslations('requestDesk');
  const [open, setOpen] = useState(false);
  const [value, setValue] = useState(clauses[field] ?? '');
  const choices = options[field];
  function choose(v: string) {
    apply(assignClause(clauses, field, v));
    setOpen(false);
  }
  const valid = validField(field, value);
  const title = t(field);
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        setValue(clauses[field] ?? '');
      }}
    >
      <PopoverTrigger asChild>
        <Button
          variant='ghost'
          className={
            compact
              ? 'w-full min-w-0 justify-between px-1 text-start'
              : 'justify-between w-full px-1 whitespace-normal h-auto min-h-9 text-start'
          }
          size='sm'
        >
          <span className='min-w-0 truncate'>
            {title}
            {clauses[field] && (
              <span
                className={
                  compact
                    ? 'ml-1 text-primary font-mono'
                    : 'block truncate text-primary font-mono'
                }
              >
                {clauses[field]}
              </span>
            )}
          </span>
          <ChevronRight aria-hidden='true' className='size-4' />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        side='right'
        align='start'
        className='flex flex-col gap-2 max-w-[90vw]'
      >
        <span className='text-sm font-medium'>{title}</span>
        <code className='text-muted-foreground text-xs'>{field}</code>
        {choices ? (
          <div className='grid grid-cols-2 gap-1'>
            {choices.map((v) => (
              <Button
                key={v}
                size='sm'
                variant={clauses[field] === v ? 'secondary' : 'ghost'}
                className='whitespace-normal h-auto min-h-9'
                onClick={() => choose(v)}
              >
                {field === 'http_method' ? v : t(v)}
              </Button>
            ))}
          </div>
        ) : (
          <form
            className='flex flex-col gap-2'
            onSubmit={(e) => {
              e.preventDefault();
              if (valid) choose(value);
            }}
          >
            <Input
              aria-label={title}
              value={value}
              maxLength={1024}
              autoComplete='off'
              onChange={(e) => setValue(e.target.value)}
              aria-invalid={!!value && !valid}
            />
            {value && !valid && <ErrorInline message={t('invalid')} />}
            <Button size='sm' disabled={!valid}>
              {t('apply')}
            </Button>
          </form>
        )}
        {clauses[field] && (
          <Button size='sm' variant='outline' onClick={() => choose('')}>
            {t('remove')}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  );
}

export function RequestFacets({
  compact = false,
  ...props
}: Props & { compact?: boolean }) {
  const t = useTranslations('requestDesk');
  const [needle, setNeedle] = useState('');
  const matches = fields.filter((k) =>
    (k + ' ' + t(k)).toLowerCase().includes(needle.trim().toLowerCase()),
  );
  return (
    <div
      className={
        compact
          ? 'flex min-w-0 flex-col gap-0.5'
          : 'flex min-w-0 flex-col gap-2'
      }
    >
      <h2 className='font-semibold text-sm'>{t('fields')}</h2>
      <SearchInput
        value={needle}
        onValueChange={setNeedle}
        placeholder={t('find')}
        aria-label={t('find')}
        containerClassName='sm:w-full'
      />
      {!matches.length && <EmptyInline message={t('noMatches')} />}
      {matches.map((k) => (
        <Facet key={k} field={k} {...props} compact={compact} />
      ))}
    </div>
  );
}

export function RequestBar({
  clauses,
  apply,
  hours,
  range,
  onHours,
}: Props & { hours: number; range: string; onHours: (n: number) => void }) {
  const t = useTranslations('requestDesk');
  const [draft, setDraft] = useState(expression(clauses));
  const [invalid, setInvalid] = useState(false);
  const [open, setOpen] = useState(false);
  return (
    <div className='flex flex-col gap-2'>
      <div className='flex flex-wrap items-center gap-2'>
        <form
          className='flex min-w-0 flex-1 basis-72 gap-2'
          onSubmit={(e) => {
            e.preventDefault();
            const next = parseSearch(draft);
            setInvalid(!next);
            if (next) apply(next);
          }}
        >
          <SearchInput
            value={draft}
            onValueChange={(v) => {
              setDraft(v);
              setInvalid(false);
            }}
            onClear={() => apply({})}
            autoComplete='off'
            containerClassName='flex-1 min-w-0'
            placeholder={t('hint')}
            aria-label={t('query')}
            aria-invalid={invalid}
            maxLength={4096}
          />
          <Button
            variant='outline'
            size='icon'
            aria-label={t('apply')}
            type='submit'
          >
            <Search className='size-4' />
          </Button>
        </form>
        {hours === -1 ? (
          <span className='text-sm text-muted-foreground'>{t('retained')}</span>
        ) : (
          <Select
            value={String(hours)}
            onValueChange={(v) => onHours(Number(v))}
          >
            <SelectTrigger aria-label={t('time')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {hours === 0 && <SelectItem value='0'>{t('fixed')}</SelectItem>}
                {[1, 6, 24, 168, 720].map((n) => (
                  <SelectItem value={String(n)} key={n}>
                    {n < 24 ? t('hours', { n }) : t('days', { n: n / 24 })}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        )}
        <Sheet open={open} onOpenChange={setOpen}>
          <SheetTrigger asChild>
            <Button variant='outline' size='sm'>
              <SlidersHorizontal className='size-4' />
              {t('add')}
            </Button>
          </SheetTrigger>
          <SheetContent side='left' className='overflow-auto'>
            <SheetHeader>
              <SheetTitle>{t('add')}</SheetTitle>
            </SheetHeader>
            <div className='px-4 pb-4'>
              <RequestFacets
                clauses={clauses}
                apply={(next) => {
                  apply(next);
                  setOpen(false);
                }}
              />
            </div>
          </SheetContent>
        </Sheet>
      </div>
      {invalid && <ErrorInline message={t('invalid')} />}
      {hours === 0 && (
        <div className='text-muted-foreground text-xs'>{range}</div>
      )}
      {Object.keys(clauses).length > 0 && (
        <div className='flex flex-wrap gap-1'>
          {fields.map(
            (k) =>
              clauses[k] && (
                <Button
                  className='max-w-full'
                  aria-label={t('removeField', { field: t(k) })}
                  size='xs'
                  key={k}
                  variant='dashed'
                  onClick={() => apply(assignClause(clauses, k, ''))}
                >
                  <span className='truncate'>
                    {t(k)}: {clauses[k]}
                  </span>
                  <X className='size-3' />
                </Button>
              ),
          )}
        </div>
      )}
    </div>
  );
}
