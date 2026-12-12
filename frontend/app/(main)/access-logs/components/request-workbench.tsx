'use client';
import { useState } from 'react';
import Link from 'next/link';
import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import { Columns3, RefreshCw, Save, ScrollText } from 'lucide-react';
import { toast } from 'sonner';
import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { TrendChart } from '@/components/data/trend-chart';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuGroup,
  DropdownMenuContent,
  DropdownMenuCheckboxItem,
} from '@/components/ui/dropdown-menu';
import {
  Sheet,
  SheetContent,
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
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useIsMobile } from '@/hooks/use-mobile';
import {
  AccessLogService,
  type RequestSummary,
  type RequestPage,
} from '@/lib/services/openflare';
import { formatDateTime, copyTextToClipboard } from '@/lib/utils';
import {
  assignClause,
  expression,
  initialRequestSearch,
  openRequestWindow,
  requestQuery,
  type Clauses,
} from './request-filters';
import { RequestFacets, RequestBar } from './request-facets';
import { RequestInspector, RequestAction } from './request-inspector';

const columns = [
  'time',
  'remote_addr',
  'status_code',
  'waf_action',
  'host',
  'node_id',
  'duration',
] as const;
type Column = (typeof columns)[number];
const rowKey = (r: RequestSummary) =>
  r.request_id ?? r.node_id + ':' + r.logged_at + ':' + r.id;

function SearchTrend({ data }: { data: RequestPage }) {
  const fmt = useFormatter();
  const t = useTranslations('requestDesk');
  if (!data.trend?.length) return null;
  return (
    <section className='rounded-lg border border-dashed p-3 min-w-0'>
      <h2 className='text-sm font-medium'>{t('trend')}</h2>
      <TrendChart
        labels={data.trend.map((p) =>
          (data.bucket_seconds ?? 0) >= 1440
            ? formatDateTime(p.at)
            : fmt.dateTime(new Date(p.at), {
                hour: '2-digit',
                minute: '2-digit',
                hourCycle: 'h23',
              }),
        )}
        height={156}
        showSummary={false}
        series={[
          {
            label: t('allRequests'),
            values: data.trend.map((p) => p.requests),
            variant: 'area',
          },
          {
            label: t('hits'),
            values: data.trend.map((p) => p.security_hits),
            variant: 'line',
          },
        ]}
      />
    </section>
  );
}

function RequestRows({
  rows,
  visible,
  select,
  active,
}: {
  rows: RequestSummary[];
  visible: Column[];
  select: (id: string) => void;
  active?: string;
}) {
  const t = useTranslations('requestDesk');
  const fmt = useFormatter();
  return (
    <Table className='text-xs'>
      <TableHeader>
        <TableRow>
          {visible.includes('time') && <TableHead>{t('time')}</TableHead>}
          <TableHead>{t('methodPath')}</TableHead>
          {columns
            .slice(1)
            .filter((k) => visible.includes(k))
            .map((k) => (
              <TableHead key={k}>{t(k)}</TableHead>
            ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((row) => {
          const key = rowKey(row);
          const selected = active === key;
          const status = row.status_code;
          return (
            <TableRow
              key={key}
              data-state={selected ? 'selected' : undefined}
              aria-selected={selected}
              className='cursor-pointer'
              onClick={() => select(key)}
            >
              {visible.includes('time') && (
                <TableCell className='tabular-nums'>
                  <time
                    dateTime={row.logged_at}
                    title={formatDateTime(row.logged_at)}
                  >
                    {fmt.dateTime(new Date(row.logged_at), {
                      hour: '2-digit',
                      minute: '2-digit',
                      second: '2-digit',
                      hourCycle: 'h23',
                    })}
                  </time>
                </TableCell>
              )}
              <TableCell>
                <Button
                  variant='link'
                  className='max-w-48 p-0 h-auto font-mono text-xs'
                  onClick={(event) => {
                    event.stopPropagation();
                    select(key);
                  }}
                  title={row.path}
                >
                  <span className='truncate'>
                    {row.http_method || '—'} {row.path || '/'}
                  </span>
                </Button>
              </TableCell>
              {visible.includes('remote_addr') && (
                <TableCell className='font-mono'>
                  {row.remote_addr || '—'}
                </TableCell>
              )}
              {visible.includes('status_code') && (
                <TableCell>
                  <StatusBadge
                    tone={
                      status >= 500
                        ? 'destructive'
                        : status >= 400
                          ? 'warning'
                          : status >= 200 && status < 300
                            ? 'success'
                            : 'neutral'
                    }
                  >
                    {status}
                  </StatusBadge>
                </TableCell>
              )}
              {visible.includes('waf_action') && (
                <TableCell>
                  <RequestAction value={row.waf_action} />
                </TableCell>
              )}
              {visible.includes('host') && (
                <TableCell className='max-w-48 truncate'>{row.host}</TableCell>
              )}
              {visible.includes('node_id') && (
                <TableCell className='max-w-48 truncate'>
                  {row.node_name || row.node_id}
                </TableCell>
              )}
              {visible.includes('duration') && (
                <TableCell className='tabular-nums'>
                  {row.request_time_ms}
                </TableCell>
              )}
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

export function RequestWorkbench({ initial }: { initial: string }) {
  const t = useTranslations('requestDesk');
  const mobile = useIsMobile();
  const [{ clauses, window: period, valid }, setState] = useState(() =>
    initialRequestSearch(initial),
  );
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState('');
  const [visible, setVisible] = useState<Column[]>(columns.slice(0, 4));
  const filters = requestQuery(clauses, period, page);
  const result = useQuery({
    queryKey: ['openflare', 'access-logs', 'requests', filters],
    queryFn: () => AccessLogService.searchRequests(filters),
    enabled: valid,
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  const { data } = result;
  const current =
    data?.items.find((r) => rowKey(r) === selected) ??
    (!mobile ? data?.items[0] : undefined);

  function changePage(n: number) {
    setSelected('');
    setPage(n);
  }
  function apply(next: Clauses, hours = period.hours) {
    setState({
      clauses: next,
      valid: true,
      window: hours ? openRequestWindow(hours) : period,
    });
    changePage(0);
  }
  function refresh() {
    if (period.hours) apply(clauses);
    else {
      setSelected('');
      void result.refetch();
    }
  }
  async function save() {
    // An explicit, copyable link; no server-side saved search or browser storage.
    const url = new URL('/access-logs', location.origin);
    for (const [k, v] of Object.entries(clauses)) url.searchParams.set(k, v);
    if (filters.since && filters.until) {
      url.searchParams.set('since', filters.since);
      url.searchParams.set('until', filters.until);
    }
    if (await copyTextToClipboard(url.toString())) toast.success(t('saved'));
    else toast.error(t('copyFailed'));
  }
  function mode(value: string) {
    let next = assignClause(
      clauses,
      'detail_state',
      clauses.detail_state === 'available' ? '' : (clauses.detail_state ?? ''),
    );
    if (value === 'available')
      next = assignClause(next, 'detail_state', 'available');
    if (value === 'hits') next = assignClause(next, 'waf_action', 'all');
    if (value === 'allRequests') next = assignClause(next, 'waf_action', '');
    apply(next);
  }
  const active =
    clauses.detail_state === 'available'
      ? 'available'
      : clauses.waf_action && clauses.waf_action !== 'none'
        ? 'hits'
        : 'allRequests';
  const inspector = current && (
    <RequestInspector
      key={rowKey(current)}
      row={current}
      until={filters.until}
    />
  );
  return (
    <PageContainer>
      <PageHeader
        icon={ScrollText}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button asChild size='sm' variant='outline'>
              <Link href='/access-logs?tab=overview'>{t('analytics')}</Link>
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant='outline' size='sm'>
                  <Columns3 className='size-4' />
                  {t('columns')}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align='end'>
                <DropdownMenuGroup>
                  {columns.map((k) => (
                    <DropdownMenuCheckboxItem
                      checked={visible.includes(k)}
                      onCheckedChange={(show) =>
                        setVisible((old) =>
                          show ? [...old, k] : old.filter((v) => v !== k),
                        )
                      }
                      key={k}
                    >
                      {t(k)}
                    </DropdownMenuCheckboxItem>
                  ))}
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <Button
              size='icon'
              variant='outline'
              aria-label={t('refresh')}
              disabled={!valid || result.isFetching}
              onClick={refresh}
            >
              <RefreshCw className='size-4' />
            </Button>
            <Button size='sm' disabled={!valid} onClick={save}>
              <Save className='size-4' />
              {t('save')}
            </Button>
          </>
        }
      />
      {!valid ? (
        <ErrorInline message={t('invalid')} onRetry={() => apply({}, 1)} />
      ) : (
        <>
          <RequestBar
            key={expression(clauses)}
            clauses={clauses}
            apply={apply}
            hours={filters.since ? period.hours : -1}
            range={
              period.hours
                ? ''
                : formatDateTime(period.since) +
                  ' – ' +
                  formatDateTime(period.until)
            }
            onHours={(n) => apply(clauses, n)}
          />
          <div className='grid min-w-0 items-start gap-3 md:grid-cols-[minmax(0,1fr)_minmax(17rem,31%)] xl:grid-cols-[11rem_minmax(0,1fr)_minmax(19rem,30%)]'>
            <aside className='hidden rounded-lg border border-dashed p-3 xl:block'>
              <RequestFacets clauses={clauses} apply={apply} />
            </aside>
            <div className='flex flex-col min-w-0 gap-3'>
              {data && !result.error && <SearchTrend data={data} />}
              <div className='overflow-x-auto'>
                <Tabs value={active} onValueChange={mode}>
                  <TabsList variant='line'>
                    {['allRequests', 'hits', 'available'].map((value) => (
                      <TabsTrigger key={value} value={value}>
                        {t(value)}
                      </TabsTrigger>
                    ))}
                  </TabsList>
                </Tabs>
              </div>
              {result.isPending ? (
                <LoadingStateWithBorder title={t('loading')} />
              ) : result.error ? (
                <ErrorInline
                  message={t('loadFailed')}
                  onRetry={() => void result.refetch()}
                />
              ) : (
                data && (
                  <DataTableFrame
                    footer={
                      <>
                        <span className='text-xs text-muted-foreground tabular-nums'>
                          {t('totals', {
                            n: data.total_record,
                            ips: data.total_ip,
                            page: page + 1,
                          })}
                        </span>
                        <div className='flex gap-1'>
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={!page}
                            onClick={() => changePage(page - 1)}
                          >
                            {t('prev')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={!data.has_more || page >= 10000}
                            onClick={() => changePage(page + 1)}
                          >
                            {t('next')}
                          </Button>
                        </div>
                      </>
                    }
                  >
                    {data.items.length ? (
                      <RequestRows
                        visible={visible}
                        active={current && rowKey(current)}
                        rows={data.items}
                        select={setSelected}
                      />
                    ) : (
                      <EmptyInline
                        message={
                          Object.keys(clauses).length
                            ? t('noMatches')
                            : t('empty')
                        }
                      />
                    )}
                  </DataTableFrame>
                )
              )}
            </div>
            {!result.error &&
              (mobile ? (
                <Sheet
                  open={Boolean(current)}
                  onOpenChange={(open) => {
                    if (!open) setSelected('');
                  }}
                >
                  <SheetContent className='overflow-auto'>
                    <SheetHeader>
                      <SheetTitle>{t('title')}</SheetTitle>
                    </SheetHeader>
                    <div className='px-4 pb-4'>{inspector}</div>
                  </SheetContent>
                </Sheet>
              ) : (
                <aside className='rounded-lg border border-dashed min-w-0 p-3 max-h-[80dvh] overflow-auto md:sticky md:top-3'>
                  {inspector || <EmptyInline message={t('pick')} />}
                </aside>
              ))}
          </div>
        </>
      )}
    </PageContainer>
  );
}
