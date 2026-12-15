'use client';
import { Fragment, useState } from 'react';
import Link from 'next/link';
import { useInfiniteQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import { ChevronRight, Columns3, RefreshCw, ScrollText } from 'lucide-react';
import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuGroup,
  DropdownMenuContent,
  DropdownMenuCheckboxItem,
} from '@/components/ui/dropdown-menu';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  AccessLogService,
  type RequestSummary,
} from '@/lib/services/openflare';
import { useTableEnd } from '@/hooks/use-table-end';
import { formatDateTime } from '@/lib/utils';
import {
  assignClause,
  expression,
  initialRequestSearch,
  openRequestWindow,
  requestQuery,
  type Clauses,
} from './request-filters';
import { CacheOutcomeBadge } from './cache-outcome-badge';
import { RequestFacets, RequestBar } from './request-facets';
import { RequestInspector, RequestAction } from './request-inspector';

const columns = [
  'time',
  'domain',
  'remote_addr',
  'country',
  'status_code',
  'cache',
  'waf_action',
  'node_id',
  'duration',
] as const;
type Column = (typeof columns)[number];
const rowKey = (r: RequestSummary) =>
  r.request_id || r.node_id + ':' + r.logged_at + ':' + r.id;

function RequestRows({
  rows,
  visible,
  select,
  active,
  until,
  autoLoad,
  load,
}: {
  rows: RequestSummary[];
  visible: Column[];
  select: (id: string) => void;
  active: string;
  until?: string;
  autoLoad: boolean;
  load: () => void;
}) {
  const t = useTranslations('requestDesk');
  const fmt = useFormatter();
  const { scroll, sentinel } = useTableEnd(autoLoad, load);
  return (
    <Table
      className='text-xs max-sm:block'
      containerProps={{
        ref: scroll,
        className: 'min-h-0 flex-1 overflow-auto overscroll-contain',
        tabIndex: 0,
        role: 'region',
        'aria-label': t('title'),
      }}
    >
      <TableHeader className='sticky top-0 z-10 bg-background max-sm:sr-only'>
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
      <TableBody className='max-sm:block'>
        {rows.map((row) => {
          const key = rowKey(row);
          const selected = active === key;
          const status = row.status_code;
          return (
            <Fragment key={key}>
              <TableRow
                data-state={selected ? 'selected' : undefined}
                className='cursor-pointer max-sm:flex max-sm:flex-wrap max-sm:items-center max-sm:gap-x-3 max-sm:gap-y-1 max-sm:px-3 max-sm:py-2 max-sm:[&>td]:p-0'
                onClick={() => select(key)}
              >
                {visible.includes('time') && (
                  <TableCell className='tabular-nums max-sm:order-1 max-sm:text-muted-foreground'>
                    <time
                      dateTime={row.logged_at}
                      title={formatDateTime(row.logged_at)}
                    >
                      {fmt.dateTime(new Date(row.logged_at), {
                        month: '2-digit',
                        day: '2-digit',
                        hour: '2-digit',
                        minute: '2-digit',
                        second: '2-digit',
                        hourCycle: 'h23',
                      })}
                    </time>
                  </TableCell>
                )}
                <TableCell className='max-sm:w-full'>
                  <Button
                    variant='link'
                    data-testid={`request-row-toggle-${key}`}
                    className='h-auto min-h-7 max-w-full justify-start gap-1.5 p-0 font-mono text-xs sm:max-w-80'
                    aria-expanded={selected}
                    aria-controls={selected ? `details-${key}` : undefined}
                    onClick={(event) => {
                      event.stopPropagation();
                      select(key);
                    }}
                    title={row.path}
                  >
                    <ChevronRight
                      aria-hidden='true'
                      className={
                        selected
                          ? 'size-3.5 shrink-0 rotate-90'
                          : 'size-3.5 shrink-0'
                      }
                    />
                    <span className='truncate'>
                      {row.http_method || '—'} {row.path || '/'}
                    </span>
                  </Button>
                </TableCell>
                {visible.includes('domain') && (
                  <TableCell
                    className='max-w-44 truncate max-sm:order-1'
                    title={row.host}
                  >
                    {row.host || '—'}
                  </TableCell>
                )}
                {visible.includes('remote_addr') && (
                  <TableCell className='font-mono max-sm:order-2'>
                    {row.remote_addr || '—'}
                  </TableCell>
                )}
                {visible.includes('country') && (
                  <TableCell
                    className='max-w-40 truncate max-sm:order-2'
                    title={row.region}
                  >
                    {row.region || '—'}
                  </TableCell>
                )}
                {visible.includes('status_code') && (
                  <TableCell className='max-sm:order-3'>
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
                {visible.includes('cache') && (
                  <TableCell className='text-muted-foreground max-sm:order-3'>
                    <span className='sm:sr-only'>{t('cache')}: </span>
                    <CacheOutcomeBadge status={row.cache_status} />
                  </TableCell>
                )}
                {visible.includes('waf_action') && (
                  <TableCell className='max-sm:order-4'>
                    <RequestAction value={row.waf_action} />
                  </TableCell>
                )}
                {visible.includes('node_id') && (
                  <TableCell className='max-w-48 truncate max-sm:order-5'>
                    {row.node_name || row.node_id}
                  </TableCell>
                )}
                {visible.includes('duration') && (
                  <TableCell className='tabular-nums max-sm:order-5'>
                    {row.request_time_ms}
                  </TableCell>
                )}
              </TableRow>
              {selected && (
                <TableRow className='bg-muted/20 hover:bg-muted/20 max-sm:block'>
                  <TableCell
                    colSpan={visible.length + 1}
                    id={`details-${key}`}
                    className='whitespace-normal p-3 sm:p-4 max-sm:block'
                  >
                    <RequestInspector row={row} until={until} />
                  </TableCell>
                </TableRow>
              )}
            </Fragment>
          );
        })}
        {autoLoad && (
          <tr ref={sentinel} aria-hidden='true'>
            <td colSpan={visible.length + 1} className='h-px p-0' />
          </tr>
        )}
      </TableBody>
    </Table>
  );
}

export function RequestWorkbench({ initial }: { initial: string }) {
  const t = useTranslations('requestDesk');
  const [{ clauses, window: period, valid }, setState] = useState(() =>
    initialRequestSearch(initial),
  );
  const [generation, setGeneration] = useState(0);
  const [selected, setSelected] = useState('');
  const [visible, setVisible] = useState<Column[]>(columns.slice(0, 7));
  const filters = requestQuery(clauses, period, 0);
  const result = useInfiniteQuery({
    queryKey: ['openflare', 'access-logs', 'requests', filters, generation],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      AccessLogService.searchRequests({ ...filters, p: pageParam }),
    getNextPageParam: (last) =>
      last.has_more && last.items.length && last.page < 10000
        ? last.page + 1
        : undefined,
    enabled: valid,
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  const pages = result.data?.pages;
  const data = pages?.[0];
  // Late delivery can shift offset pages inside the fixed time window.
  const seen = new Set<string>();
  const rows =
    pages?.flatMap((p) =>
      p.items.filter((row) => {
        const id = rowKey(row);
        if (seen.has(id)) return false;
        seen.add(id);
        return true;
      }),
    ) ?? [];
  function load() {
    if (result.hasNextPage && !result.isFetching)
      void result.fetchNextPage({ cancelRefetch: false });
  }
  function apply(next: Clauses, hours = period.hours) {
    setSelected('');
    setState({
      clauses: next,
      valid: true,
      window: hours ? openRequestWindow(hours) : period,
    });
    setGeneration((n) => n + 1);
  }
  function refresh() {
    apply(clauses);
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
  return (
    <PageContainer fillViewport className='gap-3 sm:gap-4'>
      <PageHeader
        icon={ScrollText}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button asChild size='sm' variant='outline'>
              <Link href='/access-logs?tab=list'>{t('analytics')}</Link>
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
          </>
        }
      />
      {!valid ? (
        <ErrorInline message={t('invalid')} onRetry={() => apply({}, 1)} />
      ) : (
        <div className='@container/desk flex min-h-0 flex-1 flex-col gap-3 [container-type:size]'>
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
          <div className='flex min-h-0 min-w-0 flex-1 gap-3'>
            <aside className='hidden w-48 shrink-0 self-start rounded-lg border border-dashed p-3 [@container_desk_(min-width:48rem)_and_(min-height:36rem)]:block'>
              <RequestFacets clauses={clauses} apply={apply} compact />
            </aside>
            <section className='flex min-h-0 min-w-0 flex-1 flex-col gap-2'>
              <div className='shrink-0'>
                <Tabs value={active} onValueChange={mode}>
                  <TabsList
                    variant='line'
                    className='max-w-full flex-wrap data-[orientation=horizontal]:h-auto min-h-9'
                  >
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
              ) : result.error && !data ? (
                <ErrorInline
                  message={t('loadFailed')}
                  onRetry={() => void result.refetch()}
                />
              ) : (
                data && (
                  <DataTableFrame
                    className='min-h-0 flex-1 gap-2'
                    frameClassName='flex min-h-0 flex-1 flex-col'
                    footer={
                      <>
                        <span className='text-xs text-muted-foreground tabular-nums'>
                          {t('loadedTotals', {
                            n: data.total_record,
                            ips: data.total_ip,
                            loaded: rows.length,
                          })}
                        </span>
                        {result.isFetchingNextPage ? (
                          <span
                            role='status'
                            className='text-xs text-muted-foreground'
                          >
                            {t('loading')}
                          </span>
                        ) : result.isFetchNextPageError ? (
                          <ErrorInline
                            message={t('loadFailed')}
                            onRetry={load}
                          />
                        ) : (
                          result.hasNextPage &&
                          typeof IntersectionObserver === 'undefined' && (
                            <Button size='sm' variant='outline' onClick={load}>
                              {t('loadMore')}
                            </Button>
                          )
                        )}
                      </>
                    }
                  >
                    {data.items.length ? (
                      <RequestRows
                        visible={visible}
                        active={selected}
                        until={filters.until}
                        rows={rows}
                        load={load}
                        autoLoad={
                          result.hasNextPage &&
                          !result.isFetching &&
                          !result.isFetchNextPageError
                        }
                        select={(key) =>
                          setSelected((open) => (open === key ? '' : key))
                        }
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
            </section>
          </div>
        </div>
      )}
    </PageContainer>
  );
}
