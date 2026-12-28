'use client';
import { useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Check, ChevronRight, Search, SlidersHorizontal } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { SearchInput, EmptyInline, ErrorInline } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command';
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
import catalog from '@/lib/openflare/attack-rule-catalog.generated.json';
import { NodeService } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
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

function Picker({
  field,
  label,
  children,
}: {
  field: Field;
  label: string;
  children: ReactNode;
}) {
  const t = useTranslations('requestDesk');
  return (
    <Command className='min-w-0'>
      <CommandInput
        data-testid={`request-facet-search-${field}`}
        aria-label={label}
        placeholder={label}
      />
      <CommandList className='max-h-64'>
        <CommandEmpty>{t('optionsEmpty')}</CommandEmpty>
        <CommandGroup>{children}</CommandGroup>
      </CommandList>
    </Command>
  );
}

function PickerItem({
  field,
  value,
  keywords,
  title,
  selected,
  onSelect,
  children,
}: {
  field: Field;
  value: string;
  keywords: string[];
  title: string;
  selected?: string;
  onSelect: (value: string) => void;
  children: ReactNode;
}) {
  const t = useTranslations('requestDesk');
  return (
    <CommandItem
      value={value}
      keywords={keywords}
      data-testid={`request-facet-option-${field}-${value}`}
      title={title}
      onSelect={() => onSelect(value)}
    >
      {children}
      {selected === value && (
        <>
          <Check aria-hidden='true' />
          <span className='sr-only'>{t('selected')}</span>
        </>
      )}
    </CommandItem>
  );
}

function NodeOptions({
  selected,
  onSelect,
}: {
  selected?: string;
  onSelect: (value: string) => void;
}) {
  const t = useTranslations('requestDesk');
  const nodes = useQuery({
    queryKey: ['openflare', 'nodes', 'all'],
    queryFn: () => NodeService.listNodes(),
    staleTime: 60_000,
  });
  if (nodes.isPending)
    return (
      <p
        role='status'
        className='text-muted-foreground py-4 text-center text-sm'
      >
        {t('optionsLoading')}
      </p>
    );
  if (nodes.isError)
    return (
      <ErrorInline
        message={t('nodesFailed')}
        onRetry={() => void nodes.refetch()}
      />
    );
  const edgeNodes = nodes.data.filter(
    (node) => !node.node_type || node.node_type === 'edge_node',
  );
  return (
    <Picker field='node_id' label={t('searchOptions')}>
      {edgeNodes.map((node) => (
        <PickerItem
          key={node.node_id}
          field='node_id'
          value={node.node_id}
          keywords={[node.name, node.ip]}
          title={node.name || node.node_id}
          selected={selected}
          onSelect={onSelect}
        >
          <span className='min-w-0 grow truncate'>
            {node.name || node.node_id}
          </span>
          {node.name && node.name !== node.node_id && (
            <span className='text-muted-foreground shrink-0 font-mono text-xs'>
              {node.node_id}
            </span>
          )}
        </PickerItem>
      ))}
    </Picker>
  );
}

function RuleOptions({
  selected,
  onSelect,
}: {
  selected?: string;
  onSelect: (value: string) => void;
}) {
  const protection = useTranslations('attackProtection');
  const logs = useTranslations('attackLogs');
  return (
    <Picker field='rule_id' label={protection('catalog.search')}>
      {catalog.rules.map((rule) => {
        const id = String(rule.id);
        const label = logs.has(`rules.${rule.id}`)
          ? logs(`rules.${rule.id}`)
          : rule.message;
        return (
          <PickerItem
            key={rule.id}
            field='rule_id'
            value={id}
            keywords={[rule.message, label]}
            title={label}
            selected={selected}
            onSelect={onSelect}
          >
            <span className='text-muted-foreground shrink-0 font-mono text-xs'>
              {rule.id}
            </span>
            <span className='min-w-0 grow truncate'>{label}</span>
          </PickerItem>
        );
      })}
    </Picker>
  );
}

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
  const isPicker = field === 'node_id' || field === 'rule_id';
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
          data-testid={`request-facet-${field}`}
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
        className={cn('flex flex-col gap-2 max-w-[90vw]', isPicker && 'w-80')}
      >
        <span className='text-sm font-medium'>{title}</span>
        <code className='text-muted-foreground text-xs'>{field}</code>
        {choices ? (
          <div className='grid grid-cols-2 gap-1'>
            {choices.map((v) => (
              <Button
                key={v}
                size='sm'
                data-testid={`request-facet-choice-${field}-${v}`}
                variant={clauses[field] === v ? 'secondary' : 'ghost'}
                className={cn(
                  'whitespace-normal h-auto min-h-9',
                  field === 'status_class' && 'font-mono',
                )}
                onClick={() => choose(v)}
              >
                {field === 'http_method' || field === 'status_class' ? v : t(v)}
              </Button>
            ))}
          </div>
        ) : field === 'node_id' ? (
          <NodeOptions selected={clauses[field]} onSelect={choose} />
        ) : field === 'rule_id' ? (
          <RuleOptions selected={clauses[field]} onSelect={choose} />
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
            <Button
              variant='outline'
              size='sm'
              className='[@container_desk_(min-width:48rem)_and_(min-height:36rem)]:hidden'
            >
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
    </div>
  );
}
