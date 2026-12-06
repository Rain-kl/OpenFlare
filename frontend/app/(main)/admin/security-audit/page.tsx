// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useId, useRef, useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useLocale, useTranslations } from 'next-intl';
import { Eye, FileSearch, ScrollText } from 'lucide-react';
import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  KeyValueGrid,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import services from '@/lib/services';
import type {
  AutomationAuditEntry,
  AutomationAuditFilters,
} from '@/lib/services/automation';
import { normalizeLocale } from '@/i18n/config';
import { formatDateTime } from '@/lib/utils';

const pageSize = 20;

export default function SecurityAuditPage() {
  const t = useTranslations('automation.audit');
  const title = useTranslations('layout.nav');
  const locale = normalizeLocale(useLocale());
  const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const filterId = useId();
  const filterButton = useRef<HTMLButtonElement>(null);
  const detailTrigger = useRef<HTMLButtonElement>(null);
  const [search, setSearch] = useState('');
  const [filters, setFilters] = useState<AutomationAuditFilters>({});
  const [page, setPage] = useState(1);
  const [invalidRange, setInvalidRange] = useState(false);
  const [selected, setSelected] = useState<AutomationAuditEntry | null>(null);
  const query = useQuery({
    queryKey: ['admin', 'automation', 'audit', filters, page],
    queryFn: ({ signal }) =>
      services.automation.listAudit(
        { ...filters, page, page_size: pageSize },
        signal,
      ),
  });

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const values = new FormData(event.currentTarget);
    const value = (name: string) => String(values.get(name) ?? '').trim();
    const from = value('from');
    const to = value('to');
    if (from && to && from > to) {
      setInvalidRange(true);
      return;
    }
    setInvalidRange(false);
    const transport = value('transport');
    const status = value('status_code');
    const replayed = value('replayed');
    setPage(1);
    setFilters({
      search: search.trim() || undefined,
      operation: value('operation') || undefined,
      transport:
        transport === 'cli' || transport === 'mcp' ? transport : undefined,
      status_code: status ? Number(status) : undefined,
      replayed:
        replayed === 'all' || !replayed ? undefined : replayed === 'true',
      from: from ? new Date(from).toISOString() : undefined,
      to: to ? new Date(to).toISOString() : undefined,
    });
  }

  const entries = query.data?.results ?? [];
  const total = query.data?.total ?? 0;
  const totalPages = Math.min(
    1_000_000,
    Math.max(1, Math.ceil(total / pageSize)),
  );
  const filtered = Object.values(filters).some((value) => value !== undefined);
  const statusLabel = (entry: AutomationAuditEntry) =>
    entry.status_code === 0 ? t('pending') : String(entry.status_code);
  const sourceLabel = (transport: AutomationAuditEntry['transport']) =>
    transport === 'mcp' ? 'MCP' : 'CLI / REST';

  return (
    <PageContainer className='flex min-w-0 flex-col gap-4'>
      <PageHeader
        icon={FileSearch}
        title={title('securityAudit')}
        description={t('description')}
        actions={
          <Button
            variant='outline'
            size='sm'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t('refresh')}
          </Button>
        }
      />
      <form onSubmit={applyFilters} className='flex flex-wrap items-end gap-3'>
        <div className='grid min-w-0 gap-1.5'>
          <Label htmlFor={`${filterId}-search`}>{t('search')}</Label>
          <SearchInput
            id={`${filterId}-search`}
            value={search}
            onValueChange={setSearch}
            maxLength={128}
          />
        </div>
        <Label className='grid gap-1.5'>
          {t('operation')}
          <Input name='operation' maxLength={128} className='border-dashed' />
        </Label>
        <div className='grid gap-1.5'>
          <Label htmlFor={`${filterId}-transport`}>{t('transport')}</Label>
          <Select name='transport' defaultValue='all'>
            <SelectTrigger
              id={`${filterId}-transport`}
              className='w-full border-dashed'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value='all'>{t('all')}</SelectItem>
              <SelectItem value='cli'>{sourceLabel('cli')}</SelectItem>
              <SelectItem value='mcp'>{sourceLabel('mcp')}</SelectItem>
            </SelectContent>
          </Select>
        </div>
        <Label className='grid gap-1.5'>
          {t('status')}
          <Input
            name='status_code'
            type='number'
            min={0}
            max={599}
            className='w-24 border-dashed tabular-nums'
          />
        </Label>
        <div className='grid gap-1.5'>
          <Label htmlFor={`${filterId}-replayed`}>{t('replay')}</Label>
          <Select name='replayed' defaultValue='all'>
            <SelectTrigger
              id={`${filterId}-replayed`}
              className='w-full border-dashed'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value='all'>{t('all')}</SelectItem>
              <SelectItem value='true'>{t('replayed')}</SelectItem>
              <SelectItem value='false'>{t('original')}</SelectItem>
            </SelectContent>
          </Select>
        </div>
        <Label className='grid gap-1.5'>
          {t('from')}
          <Input name='from' type='datetime-local' className='border-dashed' />
        </Label>
        <Label className='grid gap-1.5'>
          {t('to')}
          <Input name='to' type='datetime-local' className='border-dashed' />
        </Label>
        <Button ref={filterButton} type='submit' size='sm' className='ms-auto'>
          {t('apply')}
        </Button>
      </form>
      {invalidRange && <ErrorInline message={t('invalidRange')} />}
      {query.isPending ? (
        <LoadingStateWithBorder icon={ScrollText} description={t('loading')} />
      ) : query.isError ? (
        <ErrorInline
          message={t('loadError')}
          onRetry={() => void query.refetch()}
        />
      ) : entries.length === 0 ? (
        <EmptyStateWithBorder
          icon={ScrollText}
          description={t(filtered || page > 1 ? 'noMatches' : 'empty')}
        />
      ) : (
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow className='border-dashed'>
                <TableHead>{t('time')}</TableHead>
                <TableHead>{t('user')}</TableHead>
                <TableHead>{t('transport')}</TableHead>
                <TableHead>{t('operation')}</TableHead>
                <TableHead>{t('status')}</TableHead>
                <TableHead className='text-center'>
                  <span className='sr-only'>{t('details')}</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.map((entry) => (
                <TableRow key={entry.request_id} className='border-dashed'>
                  <TableCell className='tabular-nums'>
                    {formatDateTime(entry.created_at, locale, timeZone)}
                  </TableCell>
                  <TableCell className='max-w-44 truncate'>
                    {entry.username || '—'}
                  </TableCell>
                  <TableCell>{sourceLabel(entry.transport)}</TableCell>
                  <TableCell className='font-mono text-xs'>
                    {entry.operation_id || '—'}
                  </TableCell>
                  <TableCell>
                    <div className='flex items-center gap-1'>
                      <StatusBadge
                        className='tabular-nums'
                        tone={
                          entry.status_code === 200
                            ? 'success'
                            : entry.status_code >= 500
                              ? 'destructive'
                              : 'warning'
                        }
                      >
                        {statusLabel(entry)}
                      </StatusBadge>
                      {entry.idempotent_replayed && (
                        <StatusBadge tone='info'>{t('replayed')}</StatusBadge>
                      )}
                    </div>
                  </TableCell>
                  <TableCell className='text-center'>
                    <ListActions align='center'>
                      <ListActionButton
                        icon={Eye}
                        label={t('details')}
                        onClick={(event) => {
                          detailTrigger.current = event.currentTarget;
                          setSelected(entry);
                        }}
                      />
                    </ListActions>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DataTableFrame>
      )}
      {(totalPages > 1 || page > 1) && (
        <div className='flex flex-wrap items-center justify-between gap-2 text-sm text-muted-foreground'>
          <span className='tabular-nums'>
            {t('pagination', { total, page, totalPages })}
          </span>
          <div className='flex gap-2'>
            <Button
              variant='outline'
              size='sm'
              disabled={page <= 1 || query.isFetching}
              onClick={() => setPage(page - 1)}
            >
              {t('previous')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={page >= totalPages || query.isFetching}
              onClick={() => setPage(page + 1)}
            >
              {t('next')}
            </Button>
          </div>
        </div>
      )}
      <Sheet
        open={!!selected}
        onOpenChange={(open) => {
          if (!open) setSelected(null);
        }}
      >
        <SheetContent
          className='w-full overflow-y-auto sm:max-w-lg'
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            (detailTrigger.current?.isConnected
              ? detailTrigger.current
              : filterButton.current
            )?.focus();
          }}
        >
          {selected && (
            <>
              <SheetHeader>
                <SheetTitle>{t('details')}</SheetTitle>
                <SheetDescription className='font-mono wrap-anywhere'>
                  {selected.operation_id || selected.path}
                </SheetDescription>
              </SheetHeader>
              <KeyValueGrid
                className='px-4 pb-4'
                items={[
                  {
                    label: t('requestId'),
                    value: selected.request_id,
                    mono: true,
                    fullWidth: true,
                  },
                  { label: t('user'), value: selected.username || '—' },
                  {
                    label: t('userId'),
                    value: selected.user_id === '0' ? '—' : selected.user_id,
                    mono: true,
                  },
                  {
                    label: t('transport'),
                    value: sourceLabel(selected.transport),
                  },
                  {
                    label: t('clientIp'),
                    value: selected.client_ip || '—',
                    mono: true,
                  },
                  {
                    label: t('grantId'),
                    value: selected.grant_id || '—',
                    mono: true,
                    fullWidth: true,
                  },
                  {
                    label: t('effect'),
                    value: selected.effect ? t(selected.effect) : '—',
                  },
                  {
                    label: t('route'),
                    value: `${selected.method} ${selected.path}`,
                    mono: true,
                    fullWidth: true,
                  },
                  {
                    label: t('target'),
                    value: selected.target_summary || '—',
                    mono: true,
                    fullWidth: true,
                  },
                  {
                    label: t('status'),
                    value: statusLabel(selected),
                    mono: selected.status_code > 0,
                  },
                  {
                    label: t('errorCode'),
                    value: selected.error_code || '—',
                    mono: true,
                  },
                  {
                    label: t('replay'),
                    value: t(
                      selected.idempotent_replayed ? 'replayed' : 'original',
                    ),
                  },
                  {
                    label: t('duration'),
                    value: selected.status_code
                      ? t('milliseconds', { value: selected.duration_ms })
                      : '—',
                  },
                  {
                    label: t('keyHash'),
                    value: selected.idempotency_key_hash || '—',
                    mono: true,
                    fullWidth: true,
                  },
                  {
                    label: t('time'),
                    value: formatDateTime(
                      selected.created_at,
                      locale,
                      timeZone,
                    ),
                    fullWidth: true,
                  },
                ]}
              />
            </>
          )}
        </SheetContent>
      </Sheet>
    </PageContainer>
  );
}
