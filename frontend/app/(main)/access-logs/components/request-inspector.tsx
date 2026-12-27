'use client';
import Link from 'next/link';
import { ipProfileHref } from '@/lib/utils/ip-profile';
import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import {
  ErrorInline,
  EmptyInline,
  LoadingState,
  KeyValueGrid,
  StatusBadge,
} from '@/components/common';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { Button } from '@/components/ui/button';
import {
  AccessLogService,
  type RequestSummary,
} from '@/lib/services/openflare';
import { CacheOutcomeBadge } from './cache-outcome-badge';
import { RequestFailureSummary } from './request-failure-summary';
import { RequestSecurity } from './request-security';
import { RequestIdentifier } from './request-identifier';

export function RequestAction({ value }: { value?: string }) {
  const t = useTranslations('requestDesk');
  if (value === 'blocked')
    return <StatusBadge tone='destructive'>{t('blocked')}</StatusBadge>;
  if (value === 'observed')
    return <StatusBadge tone='warning'>{t('observed')}</StatusBadge>;
  return <StatusBadge tone='neutral'>{value || t('none')}</StatusBadge>;
}

function RequestOverview({ item }: { item: RequestSummary }) {
  const profile = ipProfileHref(item.remote_addr, item.logged_at);
  const tip = useTranslations('ipProfiles');
  const t = useTranslations('requestDesk');
  return (
    <div className='flex flex-col gap-3 text-sm'>
      <RequestFailureSummary item={item} />
      <KeyValueGrid
        columns={4}
        className='grid-cols-2'
        dashed={false}
        compact
        items={[
          {
            label: t('methodPath'),
            value: [item.http_method, item.path].join(' '),
            mono: true,
          },
          { label: t('domain'), value: item.host || '—' },
          { label: t('site'), value: item.site_route_id || '—', mono: true },
          {
            label: t('remote_addr'),
            value: profile ? (
              <Link
                className='text-primary hover:underline'
                aria-label={tip('open', { ip: item.remote_addr })}
                href={profile}
              >
                {item.remote_addr}
              </Link>
            ) : (
              item.remote_addr || '—'
            ),
            mono: true,
          },
          { label: t('country'), value: item.region || '—' },
          { label: t('source'), value: item.client_ip_source || '—' },
          { label: t('peer'), value: item.peer_addr || '—', mono: true },
          { label: t('node_id'), value: item.node_name || item.node_id || '—' },
          { label: t('status_code'), value: item.status_code },
          {
            label: t('cache'),
            value: <CacheOutcomeBadge status={item.cache_status} />,
          },
          { label: t('duration'), value: item.request_time_ms },
          {
            label: t('volume'),
            value: item.request_length + ' / ' + item.bytes_sent,
          },
          {
            label: t('detail_state'),
            value: item.detail_state ? t(item.detail_state) : t('historic'),
          },
          { label: t('agent'), value: item.user_agent || '—' },
        ]}
      />
    </div>
  );
}

function decodeBase64Preview(encoded: string): string {
  try {
    const binary = atob(encoded);
    const bytes = Uint8Array.from(binary, (ch) => ch.charCodeAt(0));
    return new TextDecoder('utf-8', { fatal: false }).decode(bytes);
  } catch {
    return encoded;
  }
}

// Mount only after explicit selection. A tab change or selection change
// removes the observer; never persist the projection or retry an audited read.
function Projection({ id }: { id: string }) {
  const t = useTranslations('requestDesk');
  const [decodeBase64, setDecodeBase64] = useState(false);
  const detail = useQuery({
    queryKey: ['openflare', 'request-detail', id],
    queryFn: () => AccessLogService.inspectDetail(id),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  if (detail.isPending || detail.isFetching)
    return <LoadingState title={t('loading')} />;
  if (detail.error || !detail.data) {
    const status =
      detail.error && 'statusCode' in detail.error
        ? detail.error.statusCode
        : 0;
    return (
      <ErrorInline
        message={
          status === 410
            ? t('expired')
            : status === 404
              ? t('missing')
              : t('unavailable')
        }
        onRetry={() => void detail.refetch()}
      />
    );
  }
  const { data } = detail;
  const renderedBody =
    data.body != null && data.body_encoding === 'base64' && decodeBase64
      ? decodeBase64Preview(data.body)
      : data.body;
  return (
    <div className='flex min-w-0 flex-col gap-4'>
      {data.query && (
        <section className='min-w-0'>
          <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
            <h3 className='text-xs font-semibold'>{t('queryString')}</h3>
            {data.query_truncated && (
              <span className='text-xs text-muted-foreground'>
                {t('truncated')}
              </span>
            )}
          </div>
          <div
            role='region'
            tabIndex={0}
            aria-label={t('queryString')}
            className='max-h-24 overflow-y-auto overscroll-contain rounded-md border border-dashed px-3 py-2'
          >
            <pre className='whitespace-pre-wrap break-all font-mono text-xs'>
              {data.query}
            </pre>
          </div>
        </section>
      )}
      <div className='grid min-w-0 gap-4 md:grid-cols-2'>
        <section className='min-w-0'>
          <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
            <h3 className='text-xs font-semibold'>{t('headers')}</h3>
            {data.headers_truncated && (
              <span className='text-xs text-muted-foreground'>
                {t('truncated')}
              </span>
            )}
          </div>
          <div
            role='region'
            tabIndex={0}
            aria-label={t('headers')}
            className='max-h-72 overflow-y-auto overscroll-contain rounded-md border border-dashed px-3 py-1'
          >
            {!data.headers?.length && <EmptyInline message={t('absent')} />}
            {data.headers?.map(({ name, value }, i) => (
              <div
                key={name + '-' + i}
                className='grid grid-cols-[minmax(5rem,1fr)_2fr] gap-x-3 border-b border-dashed py-1.5 text-xs break-all last:border-b-0'
              >
                <code className='font-semibold'>{name}</code>
                {value === null ? (
                  <span className='text-muted-foreground'>{t('withheld')}</span>
                ) : value === '' ? (
                  <span className='font-mono text-muted-foreground'>
                    &quot;&quot;
                  </span>
                ) : (
                  <code>{value}</code>
                )}
              </div>
            ))}
          </div>
        </section>
        <section className='min-w-0'>
          <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='text-xs font-semibold'>{t('body')}</h3>
              {(data.body_truncated || data.body_state === 'over_limit') && (
                <span className='text-xs text-muted-foreground'>
                  {t('bodyTruncated')}
                </span>
              )}
            </div>
            {data.body_encoding === 'base64' && data.body != null && (
              <Button
                type='button'
                size='xs'
                variant='dashed'
                onClick={() => setDecodeBase64((prev) => !prev)}
              >
                {decodeBase64 ? t('rawBase64') : t('decodedText')}
              </Button>
            )}
          </div>
          <div
            role='region'
            tabIndex={0}
            aria-label={t('body')}
            className='max-h-72 overflow-y-auto overscroll-contain rounded-md border border-dashed p-3'
          >
            {renderedBody != null &&
            (data.body_state === 'projected' ||
              data.body_state === 'over_limit') ? (
              <pre className='whitespace-pre-wrap break-all font-mono text-xs'>
                {renderedBody}
              </pre>
            ) : (
              <EmptyInline message={t(data.body_state)} />
            )}
          </div>
        </section>
      </div>
    </div>
  );
}

function ProtectedView({ item }: { item: RequestSummary }) {
  const t = useTranslations('requestDesk');
  if (!item.request_id || item.detail_state !== 'collected')
    return (
      <EmptyInline
        message={item.detail_state ? t(item.detail_state) : t('historic')}
      />
    );
  return (
    <div className='flex flex-col gap-3'>
      <p className='text-xs text-muted-foreground'>{t('audit')}</p>
      <Projection key={item.request_id} id={item.request_id} />
    </div>
  );
}

export function RequestInspector({
  row,
  until,
}: {
  row: RequestSummary;
  until?: string;
}) {
  const t = useTranslations('requestDesk');
  const [tab, setTab] = useState('summary');
  const fmt = useFormatter();
  const id = row.request_id;
  const exact = useQuery({
    queryKey: ['openflare', 'request-summary', id],
    queryFn: () => AccessLogService.searchRequests({ request_id: id }),
    enabled: Boolean(id) && row.detections === undefined && tab === 'evidence',
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  const item = exact.data?.items.find((r) => r.request_id === id) ?? row;
  return (
    <div className='flex flex-col gap-2 min-w-0 [overflow-wrap:anywhere]'>
      <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
        <h2 className='font-semibold text-sm'>{t('inspector')}</h2>
        {id ? (
          <RequestIdentifier value={id} />
        ) : (
          <span className='text-xs'>{t('historic')}</span>
        )}
        <span className='text-xs text-muted-foreground'>
          <time dateTime={item.logged_at} title={item.logged_at}>
            {fmt.dateTime(new Date(item.logged_at), {
              dateStyle: 'short',
              timeStyle: 'medium',
            })}
          </time>
        </span>
        <RequestAction value={item.waf_action} />
      </div>
      <Tabs value={tab} onValueChange={setTab} className='min-w-0'>
        <div>
          <TabsList
            variant='line'
            className='max-w-full flex-wrap data-[orientation=horizontal]:h-auto min-h-9'
          >
            {['summary', 'payload', 'evidence'].map((k) => (
              <TabsTrigger
                key={k}
                value={k}
                data-testid={`request-inspector-tab-${k}`}
              >
                {t(k)}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>
        {tab === 'evidence' &&
          (exact.error || (exact.data && !exact.data.items.length)) && (
            <ErrorInline
              message={t('loadFailed')}
              onRetry={() => void exact.refetch()}
            />
          )}
        <TabsContent value='summary'>
          <RequestOverview item={item} />
        </TabsContent>
        <TabsContent value='payload'>
          {tab === 'payload' && <ProtectedView item={item} />}
        </TabsContent>
        <TabsContent value='evidence'>
          {exact.isFetching ? (
            <LoadingState title={t('loading')} />
          ) : (
            <RequestSecurity item={item} until={until} />
          )}
        </TabsContent>
      </Tabs>
    </div>
  );
}
