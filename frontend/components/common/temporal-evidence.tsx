'use client';

import { useInfiniteQuery } from '@tanstack/react-query';
import Link from 'next/link';
import { useFormatter, useTranslations } from 'next-intl';
import { useState } from 'react';
import { Button } from '@/components/ui/button';
import {
  AccessLogService,
  type TemporalFilters,
  type TemporalObservation,
} from '@/lib/services/openflare';
import { EmptyInline } from './empty-state';
import { ErrorInline, LoadingState } from './state-feedback';
import { StatusBadge } from './status-badge';

function Finding({ item }: { item: TemporalObservation }) {
  const t = useTranslations('temporal');
  const fmt = useFormatter();
  const stamp = (value: string) =>
    fmt.dateTime(new Date(value), { dateStyle: 'short', timeStyle: 'medium' });
  const labels: Record<string, string> = {
    'openflare/repeated-429': t('rate'),
    'openflare/repeated-attack-rule': t('rule'),
    'crowdsecurity/http-probing': t('httpProbing'),
    'openflare/unrouted-probing': t('unroutedProbing'),
    'openflare/client-error-burst': t('clientErrorBurst'),
  };
  const scenario = Object.hasOwn(labels, item.scenario)
    ? labels[item.scenario]
    : item.scenario;
  return (
    <li className='min-w-0 space-y-1 py-2 text-xs'>
      <div className='flex flex-wrap items-center gap-2'>
        <StatusBadge tone='info'>{t('observed')}</StatusBadge>
        <strong className='break-all'>{scenario}</strong>
        <span className='text-muted-foreground'>
          {t('events', { n: item.event_count })}
        </span>
      </div>
      <div className='break-all'>
        {item.host} ·{' '}
        {item.site_route_id === '0'
          ? t('unknownSite')
          : t('site', { id: item.site_route_id })}
      </div>
      <div className='text-muted-foreground tabular-nums'>
        <time dateTime={item.start}>{stamp(item.start)}</time>
        {' – '}
        <time dateTime={item.end}>{stamp(item.end)}</time>
      </div>
      <details>
        <summary
          data-testid='temporal-links'
          className='cursor-pointer text-primary'
        >
          {t('links', { n: item.request_ids.length })}
        </summary>
        <div className='mt-2 space-y-1 break-all'>
          <div>{t('available', { at: stamp(item.available_at) })}</div>
          <div>
            {item.scenario} · {item.scenario_version}
          </div>
          <div className='font-mono text-muted-foreground'>
            {item.evidence_id}
          </div>
          {item.request_ids.map((id) => (
            <div key={id}>
              <Link
                className='font-mono text-primary underline-offset-4 hover:underline'
                data-testid='temporal-request'
                prefetch={false}
                target='_blank'
                rel='noopener noreferrer'
                aria-label={t('openRequest', { id })}
                href={
                  '/access-logs?' +
                  new URLSearchParams({
                    request_id: id,
                    site_route_id: item.site_route_id,
                    exact_host: item.host,
                  }).toString()
                }
              >
                {id}
              </Link>
            </div>
          ))}
        </div>
      </details>
    </li>
  );
}

function Timeline({ filters }: { filters: TemporalFilters }) {
  const t = useTranslations('temporal');
  const td = useTranslations('requestDesk');
  const q = useInfiniteQuery({
    queryKey: ['openflare', 'access-logs', 'temporal', filters],
    initialPageParam: filters,
    queryFn: ({ pageParam }) => AccessLogService.temporal(pageParam),
    getNextPageParam: (page): TemporalFilters | undefined => {
      const last = page.items.at(-1);
      if (page.has_more && last)
        return {
          ...filters,
          since: page.since,
          until: page.until,
          before: last.end,
          before_id: last.evidence_id,
        };
    },
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  if (q.isPending) return <LoadingState title={td('loading')} />;
  if (!q.data)
    return (
      <ErrorInline message={t('failed')} onRetry={() => void q.refetch()} />
    );
  const items = q.data.pages.flatMap((page) => page.items);
  if (!items.length) return <EmptyInline message={t('empty')} />;
  return (
    <>
      <ol className='divide-y divide-dashed'>
        {items.map((item) => (
          <Finding key={item.evidence_id} item={item} />
        ))}
      </ol>
      {q.isFetchNextPageError ? (
        <ErrorInline
          message={t('failed')}
          onRetry={() => void q.fetchNextPage()}
        />
      ) : (
        q.hasNextPage && (
          <Button
            type='button'
            size='xs'
            variant='dashed'
            data-testid='temporal-more'
            disabled={q.isFetchingNextPage}
            onClick={() => void q.fetchNextPage()}
          >
            {q.isFetchingNextPage ? td('loading') : t('more')}
          </Button>
        )
      )}
    </>
  );
}

export function TemporalEvidence({
  filters,
  expanded = false,
}: {
  filters: TemporalFilters;
  expanded?: boolean;
}) {
  const t = useTranslations('temporal');
  const [open, setOpen] = useState(expanded);
  return (
    <section className='min-w-0 whitespace-normal border-t border-dashed pt-3'>
      {!expanded && (
        <Button
          type='button'
          variant='dashed'
          size='sm'
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {t('title')}
        </Button>
      )}
      {open && (
        <div className='mt-2 min-w-0 space-y-2'>
          <p className='text-xs text-muted-foreground'>
            {t(
              filters.request_id
                ? 'requestScope'
                : filters.site_route_id
                  ? 'siteScope'
                  : 'ipScope',
            )}
          </p>
          <Timeline filters={filters} />
        </div>
      )}
    </section>
  );
}
