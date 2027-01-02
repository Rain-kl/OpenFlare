'use client';

import Link from 'next/link';
import { useMemo, useState } from 'react';
import { useTranslations } from 'next-intl';
import {
  ChevronLeft,
  ChevronRight,
  FileKey,
  Plus,
  SlidersHorizontal,
  Upload,
} from 'lucide-react';
import { EmptyStateWithBorder, SearchInput } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import type { TlsCertificateListItem } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import {
  certificateInfo,
  matchesSearch,
  matchesState,
  type CertificateInfo,
  type CertificateState,
} from './certificate-model';
import {
  CertificatePreview,
  type CertificateActions,
} from './certificate-preview';
import { CertificateTable, type ExpirySortDir } from './certificate-table';

const pageSize = 10;
const tabKeys = ['all', 'valid', 'expiring', 'issues'] as const;
type TabKey = (typeof tabKeys)[number];

const allStates: CertificateState[] = [
  'valid',
  'expiring',
  'renewing',
  'applying',
  'converting',
  'failed',
  'expired',
  'scheduled',
  'unknown',
];

function matchesTab(info: CertificateInfo, status: string) {
  if (status === 'issues') {
    return info.state === 'failed' || info.state === 'expired';
  }
  return matchesState(info, status);
}

export function CertificateConsole({
  certificates,
  asOf: now,
  onApply,
  onImport,
  ...actions
}: {
  certificates: TlsCertificateListItem[];
  asOf: number;
  onApply: () => void;
  onImport: () => void;
} & CertificateActions) {
  const t = useTranslations('certificates');
  const [query, setQuery] = useState('');
  const [source, setSource] = useState('all');
  const [status, setStatus] = useState<string>('all');
  const [sortDir, setSortDir] = useState<ExpirySortDir>('asc');
  const [page, setPage] = useState(0);
  const [chosen, setChosen] = useState<number | null>(null);
  const [detailVisible, setDetailVisible] = useState(true);

  const records = useMemo(
    () =>
      certificates.map((cert) => ({ cert, info: certificateInfo(cert, now) })),
    [certificates, now],
  );

  const counts: Record<TabKey, number> = useMemo(
    () => ({
      all: records.length,
      valid: records.filter((r) => r.info.state === 'valid').length,
      expiring: records.filter((r) => matchesTab(r.info, 'expiring')).length,
      issues: records.filter((r) => matchesTab(r.info, 'issues')).length,
    }),
    [records],
  );

  const filtered = useMemo(() => {
    const matched = records.filter(
      ({ cert, info }) =>
        matchesSearch(cert, query) &&
        (source === 'all' || source === cert.provider) &&
        matchesTab(info, status),
    );
    return [...matched].sort((a, b) => {
      const aEnd = a.info.end;
      const bEnd = b.info.end;
      if (aEnd == null && bEnd == null) return a.cert.id - b.cert.id;
      if (aEnd == null) return 1;
      if (bEnd == null) return -1;
      return sortDir === 'asc' ? aEnd - bEnd : bEnd - aEnd;
    });
  }, [records, query, source, status, sortDir]);

  const pages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const current = Math.min(page, pages - 1);
  const rows = filtered.slice(
    current * pageSize,
    current * pageSize + pageSize,
  );
  const selected = rows.find((r) => r.cert.id === chosen) ?? rows[0];
  const hasDetail = detailVisible && selected != null;
  const hasCustomState =
    status !== 'all' && !tabKeys.includes(status as TabKey);

  const resetFilters = () => {
    setQuery('');
    setSource('all');
    setStatus('all');
    setPage(0);
  };

  const handleChoose = (id: number) => {
    setChosen(id);
    setDetailVisible(true);
  };

  return (
    <div
      className={cn(
        'grid min-w-0 items-start gap-6',
        hasDetail
          ? 'xl:grid-cols-[minmax(0,1fr)_340px] 2xl:grid-cols-[minmax(0,1fr)_380px]'
          : 'grid-cols-1',
      )}
    >
      <div className='flex min-w-0 flex-col gap-4'>
        <div
          role='tablist'
          aria-label={t('listTitle')}
          className='flex flex-wrap items-center gap-6 border-b border-dashed'
        >
          {tabKeys.map((key) => {
            const active = status === key;
            return (
              <button
                key={key}
                type='button'
                role='tab'
                aria-selected={active}
                data-testid={`cert-tab-${key}`}
                onClick={() => {
                  setStatus(key);
                  setPage(0);
                }}
                className={cn(
                  'relative -mb-px flex items-center gap-1.5 border-b-2 pb-2.5 text-sm transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                  active
                    ? 'border-primary font-semibold text-foreground'
                    : 'border-transparent text-muted-foreground hover:text-foreground',
                )}
              >
                <span>{t('desk.tabs.' + key)}</span>
                <span className='tabular-nums text-xs text-muted-foreground'>
                  {counts[key]}
                </span>
              </button>
            );
          })}
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          <SearchInput
            placeholder={t('desk.search')}
            aria-label={t('desk.search')}
            value={query}
            onValueChange={(v) => {
              setQuery(v);
              setPage(0);
            }}
            containerClassName='min-w-44 flex-1'
            className='h-9'
          />
          <Select
            value={source}
            onValueChange={(v) => {
              setSource(v);
              setPage(0);
            }}
          >
            <SelectTrigger
              aria-label={t('desk.allSources')}
              className='h-9 w-fit min-w-28'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value='all'>{t('desk.allSources')}</SelectItem>
                <SelectItem value='acme'>{t('sourceAcme')}</SelectItem>
                <SelectItem value='upload'>{t('sourceUpload')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          <Popover>
            <PopoverTrigger asChild>
              <Button
                variant='dashed'
                size='icon'
                aria-label={t('desk.filter')}
                data-testid='cert-filter-trigger'
                className='relative shrink-0'
              >
                <SlidersHorizontal className='size-4' aria-hidden='true' />
                {hasCustomState ? (
                  <span
                    aria-hidden='true'
                    className='absolute top-1.5 right-1.5 size-1.5 rounded-full bg-primary'
                  />
                ) : null}
              </Button>
            </PopoverTrigger>
            <PopoverContent align='end' className='w-60 space-y-3 p-3'>
              <div className='space-y-1.5'>
                <span className='text-xs font-medium text-foreground'>
                  {t('desk.columns.state')}
                </span>
                <Select
                  value={status}
                  onValueChange={(v) => {
                    setStatus(v);
                    setPage(0);
                  }}
                >
                  <SelectTrigger
                    size='sm'
                    aria-label={t('desk.allStates')}
                    className='w-full'
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value='all'>{t('desk.allStates')}</SelectItem>
                      {allStates.map((key) => (
                        <SelectItem key={key} value={key}>
                          {t('desk.states.' + key)}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </div>
              <div className='border-t border-dashed pt-2'>
                <Link
                  href='/admin/tasks?tab=schedules'
                  className='block text-xs text-muted-foreground hover:text-primary hover:underline'
                >
                  {t('desk.schedule')}
                </Link>
              </div>
            </PopoverContent>
          </Popover>
        </div>

        {!certificates.length ? (
          <EmptyStateWithBorder
            icon={FileKey}
            description={t('emptyList')}
            action={
              <div className='flex flex-wrap items-center justify-center gap-2'>
                <Button size='sm' onClick={onApply}>
                  <Plus className='size-3.5' aria-hidden='true' />
                  {t('applyTitle')}
                </Button>
                <Button variant='outline' size='sm' onClick={onImport}>
                  <Upload className='size-3.5' aria-hidden='true' />
                  {t('importCert')}
                </Button>
              </div>
            }
          />
        ) : !rows.length ? (
          <EmptyStateWithBorder
            icon={FileKey}
            description={t('desk.noMatch')}
            action={
              <Button variant='outline' size='sm' onClick={resetFilters}>
                {t('desk.clearFilters')}
              </Button>
            }
          />
        ) : (
          <div className='min-w-0 overflow-x-auto rounded-lg border border-dashed bg-card'>
            <CertificateTable
              rows={rows}
              selectedId={hasDetail ? selected?.cert.id : undefined}
              onChoose={handleChoose}
              sortDir={sortDir}
              onToggleSort={() =>
                setSortDir((dir) => (dir === 'asc' ? 'desc' : 'asc'))
              }
              now={now}
              {...actions}
            />
          </div>
        )}

        <footer className='flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-muted-foreground'>
          <span className='tabular-nums'>
            {t('desk.totalCount', { n: filtered.length })}
          </span>
          <div className='inline-flex items-center gap-1'>
            <Button
              variant='ghost'
              size='icon-sm'
              aria-label={t('desk.prev')}
              disabled={current === 0}
              onClick={() => setPage(current - 1)}
            >
              <ChevronLeft className='size-3.5' aria-hidden='true' />
            </Button>
            {pages <= 5 ? (
              Array.from({ length: pages }, (_, idx) => (
                <Button
                  key={idx}
                  variant={idx === current ? 'secondary' : 'ghost'}
                  size='icon-sm'
                  aria-current={idx === current ? 'page' : undefined}
                  className={cn(
                    'text-xs tabular-nums',
                    idx === current && 'font-semibold text-foreground',
                  )}
                  onClick={() => setPage(idx)}
                >
                  {idx + 1}
                </Button>
              ))
            ) : (
              <span className='px-2 tabular-nums'>
                {t('desk.page', { page: current + 1, total: pages })}
              </span>
            )}
            <Button
              variant='ghost'
              size='icon-sm'
              aria-label={t('desk.next')}
              disabled={current >= pages - 1}
              onClick={() => setPage(current + 1)}
            >
              <ChevronRight className='size-3.5' aria-hidden='true' />
            </Button>
          </div>
        </footer>
      </div>

      {hasDetail ? (
        <aside className='min-w-0 xl:sticky xl:top-6'>
          <CertificatePreview
            key={selected.cert.id}
            cert={selected.cert}
            info={selected.info}
            onClose={() => setDetailVisible(false)}
            {...actions}
          />
        </aside>
      ) : null}
    </div>
  );
}
