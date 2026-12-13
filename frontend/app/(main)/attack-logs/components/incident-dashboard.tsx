'use client';
import { requestMicros } from '@/lib/utils/request-time';
import { Fragment, useState } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { useTableEnd } from '@/hooks/use-table-end';
import { ipProfileHref } from '@/lib/utils/ip-profile';
import {
  ArrowRight,
  Fingerprint,
  History,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import {
  DataTableFrame,
  EmptyInline,
  ErrorInline,
  LoadingStateWithBorder,
  ListActions,
  ListActionButton,
  PageContainer,
  PageHeader,
  SectionCard,
  StatusBadge,
  TemporalEvidence,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectGroup,
  SelectItem,
} from '@/components/ui/select';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  AccessLogService,
  type SecurityIncident,
  type IncidentFilters,
  type SitePosturePage,
} from '@/lib/services/openflare';

export function incidentLink(row: SecurityIncident) {
  const q = new URLSearchParams({
    site_route_id: row.site_route_id,
    exact_host: row.host,
    remote_addr: row.remote_addr,
    waf_action: 'all',
    since: row.first,
    until: row.until,
  });
  return '/access-logs?' + q.toString();
}

function PageControls({
  page,
  more,
  change,
}: {
  page: number;
  more: boolean;
  change: (n: number) => void;
}) {
  const t = useTranslations('requestDesk');
  return (
    <div className='flex gap-1 items-center'>
      <Button
        size='sm'
        variant='outline'
        disabled={!page}
        onClick={() => change(page - 1)}
      >
        {t('prev')}
      </Button>
      <span className='px-2 tabular-nums text-sm'>{page + 1}</span>
      <Button
        size='sm'
        variant='outline'
        disabled={!more || page >= 10000}
        onClick={() => change(page + 1)}
      >
        {t('next')}
      </Button>
    </div>
  );
}
function Instant({ value }: { value: string }) {
  const fmt = useFormatter();
  return (
    <time
      title={value}
      dateTime={value}
      className='whitespace-nowrap tabular-nums'
    >
      {fmt.dateTime(new Date(value), {
        dateStyle: 'short',
        timeStyle: 'medium',
      })}
    </time>
  );
}

function SitePosture({
  pages,
  more,
  loading,
  failed,
  load,
}: {
  pages: SitePosturePage[];
  more: boolean;
  loading: boolean;
  failed: boolean;
  load: () => void;
}) {
  const t = useTranslations('incidents');
  const td = useTranslations('requestDesk');
  const common = useTranslations('common');
  const { scroll, sentinel } = useTableEnd(more && !loading && !failed, load);
  const data = pages[0];
  // Live posture can reorder a site across page boundaries.
  const seen = new Set<string>();
  const rows = pages.flatMap((page) =>
    page.items.filter((row) => {
      if (seen.has(row.site_route_id)) return false;
      seen.add(row.site_route_id);
      return true;
    }),
  );
  const summary = [
    [t('activeSites'), data.active_sites + ' / ' + data.sites],
    [t('active'), data.ongoing],
    [t('blocks'), data.blocked],
    [t('quiet'), data.quiet_sites],
  ];
  return (
    <>
      <dl className='grid grid-cols-2 gap-4 rounded-lg border border-dashed p-4 md:grid-cols-4'>
        {summary.map(([name, value]) => (
          <div key={name} className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{name}</dt>
            <dd className='text-xl font-semibold tabular-nums'>{value}</dd>
          </div>
        ))}
      </dl>
      <SectionCard
        title={t('posture')}
        description={
          <>
            {t('scope', { minutes: data.gap_seconds / 60 })} ·{' '}
            <Instant value={data.as_of} />
          </>
        }
      >
        <DataTableFrame
          footer={
            <>
              <span className='text-xs text-muted-foreground'>
                {t('outside', { n: data.outside_roster })}
              </span>
              <div className='flex min-h-8 items-center gap-2 text-xs tabular-nums text-muted-foreground'>
                {failed ? (
                  <>
                    <span role='status' className='text-destructive'>
                      {t('sitesError')}
                    </span>
                    <Button variant='outline' size='sm' onClick={load}>
                      {common('retry')}
                    </Button>
                  </>
                ) : more && typeof IntersectionObserver === 'undefined' ? (
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={loading}
                    onClick={load}
                  >
                    {td('loadMore')}
                  </Button>
                ) : (
                  <span role='status'>
                    {loading
                      ? td('loading')
                      : t('loadedSites', { n: rows.length, total: data.sites })}
                  </span>
                )}
              </div>
            </>
          }
        >
          {rows.length ? (
            <Table
              className='text-xs'
              containerProps={{
                ref: scroll,
                role: 'region',
                'aria-label': t('posture'),
                tabIndex: 0,
                // Keep the previous six-row viewport, even when fetching thirty records.
                className: 'max-h-[16.34rem] overflow-auto overscroll-contain',
              }}
            >
              <TableHeader className='sticky top-0 z-10 bg-background'>
                <TableRow>
                  {[
                    'site',
                    'state',
                    'active',
                    'blocks',
                    'requests',
                    'last',
                  ].map((k) => (
                    <TableHead key={k}>{t(k)}</TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((row) => (
                  <TableRow key={row.site_route_id}>
                    <TableCell className='max-w-60 truncate font-medium'>
                      {row.name || row.site_route_id}
                    </TableCell>
                    <TableCell>
                      <StatusBadge tone={row.ongoing ? 'warning' : 'neutral'}>
                        {t(row.ongoing ? 'recent' : 'noRecent')}
                      </StatusBadge>
                    </TableCell>
                    <TableCell>{row.ongoing}</TableCell>
                    <TableCell>{row.blocked}</TableCell>
                    <TableCell>{row.requests}</TableCell>
                    <TableCell>
                      {row.last ? <Instant value={row.last} /> : '—'}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
              {more && !failed && (
                <TableBody aria-hidden='true'>
                  <TableRow ref={sentinel}>
                    <TableCell colSpan={6} className='h-px p-0' />
                  </TableRow>
                </TableBody>
              )}
            </Table>
          ) : (
            <EmptyInline message={t('emptySites')} />
          )}
        </DataTableFrame>
      </SectionCard>
    </>
  );
}

function IncidentTable({
  rows,
  since,
  until,
}: {
  rows: SecurityIncident[];
  since: string;
  until: string;
}) {
  const [expanded, setExpanded] = useState('');
  const tt = useTranslations('temporal');
  const tip = useTranslations('ipProfiles');
  const t = useTranslations('incidents');
  return (
    <Table className='text-xs'>
      <TableHeader>
        <TableRow>
          {[
            'state',
            'source',
            'domain',
            'counts',
            'detections',
            'duration',
            'bounds',
            'action',
          ].map((k) => (
            <TableHead key={k}>{t(k)}</TableHead>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((row) => {
          const href = incidentLink(row);
          const profile = ipProfileHref(row.remote_addr, row.last);
          const seconds = Math.floor(
            (requestMicros(row.last) - requestMicros(row.first)) / 1000000,
          );
          return (
            <Fragment key={href}>
              <TableRow>
                <TableCell>
                  <StatusBadge tone={row.ongoing ? 'warning' : 'neutral'}>
                    {t(row.ongoing ? 'ongoing' : 'ended')}
                  </StatusBadge>
                </TableCell>
                <TableCell>
                  <div className='font-mono'>{row.remote_addr}</div>
                  <div className='text-muted-foreground'>
                    {row.region || '—'}
                  </div>
                </TableCell>
                <TableCell>
                  <div className='truncate max-w-64' title={row.host}>
                    {row.host}
                  </div>
                  <div className='text-muted-foreground'>
                    {row.site_route_id === '0'
                      ? t('unattributed')
                      : t('route', { id: row.site_route_id })}
                  </div>
                </TableCell>
                <TableCell className='tabular-nums'>
                  {row.blocked} / {row.requests}
                </TableCell>
                <TableCell className='tabular-nums'>
                  {row.detection_count}
                  {row.detections_truncated && <span> · {t('partial')}</span>}
                </TableCell>
                <TableCell className='tabular-nums'>
                  {t('elapsed', {
                    m: Math.floor(seconds / 60),
                    s: seconds % 60,
                  })}
                </TableCell>
                <TableCell>
                  <div className='text-muted-foreground'>
                    <Instant value={row.first} />
                  </div>
                  <Instant value={row.last} />
                </TableCell>
                <TableCell>
                  <ListActions>
                    <ListActionButton
                      label={t('open', { ip: row.remote_addr, host: row.host })}
                      icon={ArrowRight}
                      href={href}
                    />
                    {profile && row.site_route_id !== '0' && row.host && (
                      <ListActionButton
                        icon={History}
                        label={tt('inspect', {
                          ip: row.remote_addr,
                          host: row.host,
                        })}
                        aria-expanded={expanded === href}
                        onClick={() =>
                          setExpanded(expanded === href ? '' : href)
                        }
                      />
                    )}
                    {profile && (
                      <ListActionButton
                        icon={Fingerprint}
                        label={tip('open', { ip: row.remote_addr })}
                        href={profile}
                      />
                    )}
                  </ListActions>
                </TableCell>
              </TableRow>
              {expanded === href && (
                <TableRow>
                  <TableCell colSpan={8}>
                    <TemporalEvidence
                      expanded
                      filters={{
                        remote_addr: row.remote_addr,
                        site_route_id: row.site_route_id,
                        exact_host: row.host,
                        since,
                        until,
                      }}
                    />
                  </TableCell>
                </TableRow>
              )}
            </Fragment>
          );
        })}
      </TableBody>
    </Table>
  );
}

export function IncidentDashboard({ onHistory }: { onHistory: () => void }) {
  const t = useTranslations('incidents');
  const td = useTranslations('requestDesk');
  const [params, setParams] = useState<IncidentFilters>({
    hours: 1,
    p: 0,
    page_size: 12,
  });
  const [revision, setRevision] = useState(0);
  const sites = useInfiniteQuery({
    queryKey: ['openflare', 'site-posture', revision],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      AccessLogService.sitePosture({ p: pageParam, page_size: 30 }),
    getNextPageParam: (last) =>
      last.has_more && last.page < 10000 ? last.page + 1 : undefined,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const incidents = useQuery({
    queryKey: ['openflare', 'incidents', params, revision],
    queryFn: () => AccessLogService.incidents(params),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const data = incidents.data;
  function refresh() {
    setParams({ ...params, until: undefined, p: 0 });
    setRevision((old) => old + 1);
  }
  return (
    <PageContainer>
      <PageHeader
        title={t('title')}
        description={t('subtitle')}
        icon={ShieldAlert}
        actions={
          <>
            <Button variant='outline' size='sm' onClick={onHistory}>
              {t('history')}
            </Button>
            <Button
              size='sm'
              disabled={sites.isFetching || incidents.isFetching}
              onClick={refresh}
            >
              <RefreshCw className='size-4' />
              {td('refresh')}
            </Button>
          </>
        }
      />
      {sites.isPending ? (
        <LoadingStateWithBorder title={td('loading')} />
      ) : !sites.data ? (
        <ErrorInline
          message={t('sitesError')}
          onRetry={() => void sites.refetch()}
        />
      ) : (
        <SitePosture
          key={revision}
          pages={sites.data.pages}
          more={!!sites.hasNextPage}
          loading={sites.isFetchingNextPage}
          failed={sites.isFetchNextPageError}
          load={() => void sites.fetchNextPage({ cancelRefetch: false })}
        />
      )}
      <div className='flex flex-wrap gap-2 items-center justify-between'>
        <h2 className='font-medium'>{t('events')}</h2>
        <div className='flex flex-wrap gap-2'>
          <Select
            value={params.state ?? 'all'}
            onValueChange={(v) =>
              setParams({
                ...params,
                p: 0,
                state:
                  v === 'all' ? undefined : (v as IncidentFilters['state']),
                until: undefined,
              })
            }
          >
            <SelectTrigger aria-label={t('state')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {['all', 'ongoing', 'ended'].map((k) => (
                  <SelectItem key={k} value={k}>
                    {t(k)}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <Select
            value={String(params.hours)}
            onValueChange={(v) =>
              setParams({ ...params, p: 0, hours: Number(v), until: undefined })
            }
          >
            <SelectTrigger aria-label={td('time')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {[1, 6, 24].map((n) => (
                  <SelectItem value={String(n)} key={n}>
                    {td('hours', { n })}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
      </div>
      {incidents.isPending ? (
        <LoadingStateWithBorder title={td('loading')} />
      ) : incidents.error ? (
        <ErrorInline
          message={t('eventsError')}
          onRetry={() => void incidents.refetch()}
        />
      ) : (
        data && (
          <DataTableFrame
            footer={
              <>
                <span className='text-xs text-muted-foreground'>
                  {t('gap', { seconds: data.gap_seconds })} ·{' '}
                  <Instant value={data.as_of} />
                </span>
                <PageControls
                  page={data.page}
                  more={data.has_more}
                  change={(p) => setParams({ ...params, p, until: data.until })}
                />
              </>
            }
          >
            {data.items.length ? (
              <IncidentTable
                key={data.until + ':' + data.page}
                rows={data.items}
                since={data.since}
                until={data.until}
              />
            ) : (
              <EmptyInline
                message={params.state ? td('noMatches') : td('empty')}
              />
            )}
          </DataTableFrame>
        )
      )}
    </PageContainer>
  );
}
