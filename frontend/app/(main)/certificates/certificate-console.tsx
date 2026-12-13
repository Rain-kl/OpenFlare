'use client';

import Link from 'next/link';
import { useMemo, useState } from 'react';
import { useTranslations } from 'next-intl';
import {
  AlertCircle,
  ChevronLeft,
  ChevronRight,
  Clock,
  FileKey,
  ShieldCheck,
} from 'lucide-react';
import {
  EmptyStateWithBorder,
  ListActionButton,
  SearchInput,
} from '@/components/common';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { CertificateTable } from './certificate-table';
import type { TlsCertificateListItem } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import {
  certificateInfo,
  matchesState,
  matchesSearch,
  type CertificateState,
} from './certificate-model';
import {
  CertificatePreview,
  type CertificateActions,
} from './certificate-preview';

const pageSize = 10,
  states: CertificateState[] = [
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
const summaries = [
  { key: 'all', icon: FileKey, tone: 'text-foreground' },
  { key: 'valid', icon: ShieldCheck, tone: 'text-success' },
  { key: 'expiring', icon: Clock, tone: 'text-warning' },
  { key: 'failed', icon: AlertCircle, tone: 'text-destructive' },
] as const;

function Filter({
  value,
  options,
  onChange,
  label,
}: {
  value: string;
  options: { key: string; name: string }[];
  onChange: (s: string) => void;
  label: string;
}) {
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger size='sm' aria-label={label} className='w-fit min-w-24'>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          {options.map((o) => (
            <SelectItem key={o.key} value={o.key}>
              {o.name}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  );
}
export function CertificateConsole({
  certificates,
  asOf: now,
  ...actions
}: {
  certificates: TlsCertificateListItem[];
  asOf: number;
} & CertificateActions) {
  const t = useTranslations('certificates');
  const [query, setQuery] = useState(''),
    [source, setSource] = useState('all'),
    [status, setStatus] = useState('all'),
    [page, setPage] = useState(0),
    [chosen, setChosen] = useState<number | null>(null);
  const records = useMemo(
    () =>
      certificates.map((cert) => ({ cert, info: certificateInfo(cert, now) })),
    [certificates, now],
  );
  const filtered = records.filter(
    ({ cert, info }) =>
      matchesSearch(cert, query) &&
      (source === 'all' || source === cert.provider) &&
      matchesState(info, status),
  );
  const pages = Math.max(1, Math.ceil(filtered.length / pageSize)),
    current = Math.min(page, pages - 1),
    rows = filtered.slice(current * pageSize, current * pageSize + pageSize),
    selected = rows.find((r) => r.cert.id === chosen) ?? rows[0];
  const pickStatus = (s: string) => {
    setStatus(s);
    setPage(0);
  };
  const activeMetric = !query.trim() && source === 'all' ? status : null;
  const acme = certificates.filter((c) => c.provider === 'acme').length,
    upload = certificates.filter((c) => c.provider === 'upload').length;
  const counts = {
    all: records.length,
    valid: records.filter((r) => r.info.state === 'valid').length,
    expiring: records.filter((r) => matchesState(r.info, 'expiring')).length,
    failed: records.filter((r) => r.info.state === 'failed').length,
  };
  const nearest = records
    .filter((r) => matchesState(r.info, 'expiring'))
    .reduce<typeof selected | undefined>(
      (best, r) => (!best || r.info.end! < best.info.end! ? r : best),
      undefined,
    );
  const error = records.find((r) => r.info.state === 'failed');
  const more = {
    all: t('desk.sources', { acme, upload }),
    valid: t('desk.safeWindow'),
    expiring: nearest
      ? t('desk.nearest', { name: nearest.cert.name, days: nearest.info.days! })
      : t('desk.noUpcoming'),
    failed: error?.cert.name || t('desk.noIssues'),
  };
  return (
    <div className='flex min-w-0 flex-col gap-4'>
      <div className='grid min-w-0 grid-cols-2 gap-2 xl:grid-cols-4'>
        {summaries.map(({ key, icon: Icon, tone }) => (
          <button
            key={key}
            type='button'
            aria-pressed={activeMetric === key}
            onClick={() => {
              setQuery('');
              setSource('all');
              pickStatus(key);
            }}
            className={cn(
              'min-w-0 rounded-lg border border-dashed bg-card px-3 py-2.5 text-left hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring sm:px-4',
              activeMetric === key && 'border-primary/70',
            )}
          >
            <span className='flex items-center justify-between gap-2 text-xs text-muted-foreground'>
              {t('desk.metrics.' + key)}
              <Icon aria-hidden className={cn('size-4 shrink-0', tone)} />
            </span>
            <span className='mt-1 flex flex-wrap items-baseline gap-x-2'>
              <strong
                className={cn('text-xl font-semibold tabular-nums', tone)}
              >
                {counts[key]}
              </strong>
              <span
                className='truncate text-xs text-muted-foreground'
                title={more[key]}
              >
                {more[key]}
              </span>
            </span>
          </button>
        ))}
      </div>
      <section className='min-w-0 overflow-hidden rounded-lg border border-dashed bg-card'>
        <div className='flex flex-wrap items-center gap-2 border-b px-3 py-2.5 sm:px-4'>
          <h2 className='mr-1 text-sm font-semibold'>
            {t('listTitle')}{' '}
            <span className='font-normal text-muted-foreground'>
              ({filtered.length})
            </span>
          </h2>
          <SearchInput
            placeholder={t('desk.search')}
            aria-label={t('desk.search')}
            value={query}
            onValueChange={(v) => {
              setQuery(v);
              setPage(0);
            }}
            containerClassName='max-sm:order-last max-sm:basis-full sm:w-58'
            className='h-8'
          />
          <Filter
            value={source}
            label={t('desk.allSources')}
            options={[
              { key: 'all', name: t('desk.allSources') },
              { key: 'acme', name: t('sourceAcme') },
              { key: 'upload', name: t('sourceUpload') },
            ]}
            onChange={(s) => {
              setSource(s);
              setPage(0);
            }}
          />
          <Filter
            value={status}
            label={t('desk.allStates')}
            options={[
              { key: 'all', name: t('desk.allStates') },
              ...states.map((key) => ({ key, name: t('desk.states.' + key) })),
            ]}
            onChange={pickStatus}
          />
          <Link
            className='ml-auto text-xs text-muted-foreground hover:text-primary hover:underline'
            href='/admin/tasks?tab=schedules'
          >
            {t('desk.schedule')}
          </Link>
        </div>
        {!rows.length ? (
          <EmptyStateWithBorder
            icon={FileKey}
            description={
              certificates.length ? t('desk.noMatch') : t('emptyList')
            }
          />
        ) : (
          <CertificateTable
            rows={rows}
            selectedId={selected?.cert.id}
            onChoose={setChosen}
            now={now}
            {...actions}
          />
        )}
        <footer className='flex flex-wrap items-center justify-between gap-2 border-t px-3 py-2 text-xs text-muted-foreground'>
          <span>{t('desk.footer', { n: filtered.length })}</span>
          <span className='inline-flex items-center gap-2'>
            {pages > 1 && (
              <ListActionButton
                label={t('desk.prev')}
                icon={ChevronLeft}
                disabled={!current}
                onClick={() => setPage(current - 1)}
              />
            )}{' '}
            {t('desk.page', { page: current + 1, total: pages })}
            {pages > 1 && (
              <ListActionButton
                label={t('desk.next')}
                icon={ChevronRight}
                disabled={current === pages - 1}
                onClick={() => setPage(current + 1)}
              />
            )}
          </span>
        </footer>
      </section>
      {selected && (
        <CertificatePreview
          key={selected.cert.id}
          cert={selected.cert}
          info={selected.info}
          {...actions}
        />
      )}
    </div>
  );
}
