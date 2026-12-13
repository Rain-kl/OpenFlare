'use client';
import Link from 'next/link';
import { ipProfileHref } from '@/lib/utils/ip-profile';
import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Copy } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import { toast } from 'sonner';
import {
  ErrorInline,
  EmptyInline,
  LoadingState,
  KeyValueGrid,
  StatusBadge,
  TemporalEvidence,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import {
  AccessLogService,
  type RequestSummary,
} from '@/lib/services/openflare';
import { CacheOutcomeBadge } from './cache-outcome-badge';
import { copyTextToClipboard } from '@/lib/utils';

export function RequestAction({ value }: { value?: string }) {
  const t = useTranslations('requestDesk');
  if (value === 'blocked')
    return <StatusBadge tone='destructive'>{t('blocked')}</StatusBadge>;
  if (value === 'observed')
    return <StatusBadge tone='warning'>{t('observed')}</StatusBadge>;
  return <StatusBadge tone='neutral'>{value || t('none')}</StatusBadge>;
}

function Identifier({ value }: { value: string }) {
  const t = useTranslations('requestDesk');
  return (
    <div className='inline-flex min-w-0 items-center gap-1'>
      <code className='text-xs break-all'>{value}</code>
      <Button
        size='icon'
        variant='ghost'
        className='size-6 shrink-0'
        aria-label={t('copy')}
        onClick={async () => {
          if (await copyTextToClipboard(value)) toast.success(t('copied'));
          else toast.error(t('copyFailed'));
        }}
      >
        <Copy className='size-3' />
      </Button>
    </div>
  );
}

function RequestOverview({ item }: { item: RequestSummary }) {
  const profile = ipProfileHref(item.remote_addr, item.logged_at);
  const tip = useTranslations('ipProfiles');
  const t = useTranslations('requestDesk');
  const d = item.decision;
  return (
    <div className='flex flex-col gap-3 text-sm'>
      {d && (
        <div className='flex flex-col gap-1 rounded-lg border border-dashed p-3'>
          {d.display_score != null && (
            <div className='flex items-center justify-between'>
              {t('score')}
              <strong className='tabular-nums text-primary'>
                {d.display_score}
              </strong>
            </div>
          )}
          {d.score_complete === false && (
            <span className='text-muted-foreground text-xs'>
              {t('incomplete')}
            </span>
          )}
          {d.raw_units != null && (
            <span>
              {t('raw')}: {d.raw_units} / {d.raw_block_boundary ?? '—'}
            </span>
          )}
          {d.actual_action && (
            <span>
              {t('actual')}: {d.actual_action}
            </span>
          )}
          {d.family_contributions?.map(({ family_id, units }) => (
            <div key={family_id} className='flex gap-1 justify-between'>
              <code className='break-all'>{family_id}</code>
              <span>+{units}</span>
            </div>
          ))}
        </div>
      )}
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

function Evidence({ item, until }: { item: RequestSummary; until?: string }) {
  const t = useTranslations('requestDesk');
  return (
    <div className='flex flex-col gap-2 text-sm'>
      <span className='font-medium'>
        {t('detections', { n: item.detection_count })}
      </span>
      {item.detections_truncated && (
        <span className='text-xs text-muted-foreground'>{t('truncated')}</span>
      )}
      {!item.detections?.length && <EmptyInline message={t('noEvidence')} />}
      {item.request_id && item.host && item.remote_addr && (
        <TemporalEvidence
          filters={{
            remote_addr: item.remote_addr,
            site_route_id: item.site_route_id || '0',
            exact_host: item.host,
            request_id: item.request_id,
            until,
          }}
        />
      )}
      {item.detections?.map((event) => (
        <div
          className='flex flex-col gap-1 rounded-lg border border-dashed p-2'
          key={event.event_id}
        >
          <span className='text-xs text-muted-foreground'>{t('event_id')}</span>
          <Identifier value={event.event_id} />
          <KeyValueGrid
            columns={2}
            items={[
              {
                label: t('rule_id'),
                value:
                  [event.rule_id, event.rule_level]
                    .filter(Boolean)
                    .join(' · ') || '—',
              },
              { label: t('reason'), value: event.reason || '—' },
              {
                label: t('flow'),
                value: [event.flow_id, event.flow_node_id]
                  .filter(Boolean)
                  .join(' / '),
                mono: true,
              },
              {
                label: t('group'),
                value: event.attack_group_id || '—',
                mono: true,
              },
            ]}
          />
        </div>
      ))}
    </div>
  );
}

// Mount only after explicit selection. A tab change or selection change
// removes the observer; never persist the projection or retry an audited read.
function Projection({ id }: { id: string }) {
  const t = useTranslations('requestDesk');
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
  return (
    <div className='grid min-w-0 gap-4 md:grid-cols-2'>
      <section className='min-w-0'>
        <h3 className='mb-2 text-xs font-semibold'>{t('headers')}</h3>
        {data.headers_truncated && (
          <span className='text-xs text-muted-foreground'>
            {t('truncated')}
          </span>
        )}
        {!data.headers?.length && <EmptyInline message={t('absent')} />}
        {data.headers?.map(({ name, value }, i) => (
          <div
            key={name + '-' + i}
            className='grid grid-cols-[minmax(5rem,1fr)_2fr] gap-x-3 border-b border-dashed py-1.5 text-xs break-all'
          >
            <code className='font-semibold'>{name}</code>
            {value === null ? (
              <span className='text-muted-foreground'>{t('withheld')}</span>
            ) : (
              <code>{value}</code>
            )}
          </div>
        ))}
      </section>
      <section className='min-w-0'>
        <h3 className='mb-2 text-xs font-semibold'>{t('body')}</h3>
        {data.body_state === 'projected' && data.body != null ? (
          <pre className='whitespace-pre-wrap break-all font-mono text-xs'>
            {data.body}
          </pre>
        ) : (
          <EmptyInline message={t(data.body_state)} />
        )}
      </section>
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
      <Projection id={item.request_id} />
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
    enabled:
      Boolean(id) &&
      !row.detections &&
      !row.decision &&
      (Boolean(row.waf_action) ||
        row.detection_count > 0 ||
        tab === 'evidence'),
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
          <Identifier value={id} />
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
        <div className='overflow-x-auto'>
          <TabsList variant='line'>
            {['summary', 'payload', 'evidence'].map((k) => (
              <TabsTrigger key={k} value={k}>
                {t(k)}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>
        {(tab === 'summary' || tab === 'evidence') &&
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
            <Evidence item={item} until={until} />
          )}
        </TabsContent>
      </Tabs>
    </div>
  );
}
