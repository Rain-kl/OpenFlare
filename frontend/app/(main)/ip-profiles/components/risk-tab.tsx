import { useQuery } from '@tanstack/react-query';
import Link from 'next/link';
import { useFormatter, useTranslations } from 'next-intl';
import {
  StatusBadge,
  TemporalEvidence,
  ErrorInline,
  EmptyInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { AccessLogService } from '@/lib/services/openflare';
import { ProfileScore } from './profile-score';
import { requestHref, type ProfileScope } from './profile-scope';

const knownSignalCategories = new Set([
  'attack_block',
  'recon_probing',
  'client_abuse',
  'rate_abuse',
]);

export function RiskTab({ scope }: { scope: ProfileScope }) {
  const t = useTranslations('ipProfiles');
  const td = useTranslations('requestDesk');
  const fmt = useFormatter();
  const a = scope.row.assessment;
  const filters = {
    remote_addr: scope.row.remote_addr,
    since: scope.since,
    until: scope.until,
    waf_action: scope.action ?? 'all',
    p: 0,
    page_size: 8,
  };
  const records = useQuery({
    queryKey: ['openflare', 'access-logs', 'ip-timeline', filters],
    queryFn: () => AccessLogService.searchRequests(filters),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-wrap gap-4 items-center justify-between'>
        <div>
          <div className='text-xs text-muted-foreground mb-1'>{t('score')}</div>
          <div className='flex gap-2 items-center'>
            <ProfileScore assessment={a} large />
          </div>
        </div>
        <div>
          <div className='text-xs text-muted-foreground mb-1'>
            {a.episodes === undefined ? t('confidence') : t('coverage')}
          </div>
          <span className='font-medium tabular-nums'>
            {a.status === 'scored' && a.confidence !== null
              ? fmt.number(a.confidence, {
                  style: 'percent',
                  maximumFractionDigits: 1,
                })
              : '—'}
          </span>
        </div>
      </div>
      {a.status === 'pending' && (
        <p className='text-muted-foreground text-xs'>{t('pendingHint')}</p>
      )}
      {a.status === 'scored' && a.model_version && a.assessed_at && (
        <div className='text-xs text-muted-foreground break-all'>
          {a.model_version} ·{' '}
          {fmt.dateTime(new Date(a.assessed_at), {
            dateStyle: 'short',
            timeStyle: 'medium',
          })}
        </div>
      )}
      {a.status === 'scored' && a.episodes !== undefined && (
        <p className='text-xs text-muted-foreground'>
          {t('basis', {
            episodes: a.episodes,
            eligible: a.eligible ?? 0,
            observed: a.observed ?? 0,
          })}
        </p>
      )}
      {a.window_truncated && (
        <p className='text-xs text-muted-foreground'>{t('limited')}</p>
      )}
      {a.mixed_traffic && (
        <div className='rounded-md border border-dashed px-3 py-2 text-xs text-muted-foreground'>
          <div className='font-medium text-foreground'>{t('mixedTraffic')}</div>
          <p className='mt-0.5 leading-relaxed'>{t('mixedTrafficHint')}</p>
        </div>
      )}
      {!!a.signals?.length && (
        <section className='border-t border-dashed pt-3 space-y-2'>
          <h3 className='text-sm font-semibold'>{t('signalsTitle')}</h3>
          <ul className='space-y-2'>
            {a.signals.map((sig) => (
              <li
                key={sig.category}
                className='rounded-md border border-dashed p-2.5 text-xs'
              >
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div className='flex flex-wrap items-center gap-2'>
                    <span className='font-medium'>
                      {knownSignalCategories.has(sig.category)
                        ? t(`signalCategories.${sig.category}`)
                        : sig.category}
                    </span>
                    {sig.taxonomy && (
                      <StatusBadge tone='neutral'>
                        <span className='font-mono'>{sig.taxonomy}</span>
                      </StatusBadge>
                    )}
                  </div>
                  <span className='font-semibold tabular-nums'>
                    +{fmt.number(sig.points)}
                  </span>
                </div>
                <div className='mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground tabular-nums'>
                  <span>
                    {t('signalSummary', {
                      episodes: fmt.number(sig.episodes),
                      events: fmt.number(sig.events),
                    })}
                  </span>
                  {!!sig.targets && (
                    <span>
                      {t('signalTargets', {
                        targets: fmt.number(sig.targets),
                      })}
                    </span>
                  )}
                  {sig.last_seen && (
                    <span>
                      {fmt.dateTime(new Date(sig.last_seen), {
                        dateStyle: 'short',
                        timeStyle: 'short',
                      })}
                    </span>
                  )}
                </div>
              </li>
            ))}
          </ul>
        </section>
      )}
      <TemporalEvidence
        filters={{
          remote_addr: scope.row.remote_addr,
          since: scope.since,
          until: scope.until,
        }}
      />
      <section className='border-t border-dashed pt-3'>
        <div className='flex flex-wrap justify-between items-center gap-2 mb-3'>
          <h3 className='text-sm font-semibold'>{t('timeline')}</h3>
          <span className='text-xs text-muted-foreground'>{t('recent')}</span>
        </div>
        {records.isPending ? (
          <LoadingStateWithBorder title={td('loading')} />
        ) : records.error ? (
          <ErrorInline
            message={td('loadFailed')}
            onRetry={() => void records.refetch()}
          />
        ) : !records.data.items.length ? (
          <EmptyInline message={t('none')} />
        ) : (
          <ol className='space-y-3'>
            {records.data.items.map((row) => (
              <li
                key={
                  row.request_id ||
                  row.node_id + ':' + row.logged_at + ':' + row.id
                }
                className='grid grid-cols-[auto_minmax(0,1fr)] gap-3 text-xs'
              >
                <time
                  dateTime={row.logged_at}
                  title={row.logged_at}
                  className='text-muted-foreground tabular-nums'
                >
                  {fmt.dateTime(new Date(row.logged_at), {
                    month: '2-digit',
                    day: '2-digit',
                  })}
                  <br />
                  {fmt.dateTime(new Date(row.logged_at), {
                    timeStyle: 'medium',
                  })}
                </time>
                <div className='border-l border-dashed pl-3 space-y-1.5'>
                  <div className='flex items-center gap-2 flex-wrap'>
                    <StatusBadge
                      tone={
                        row.waf_action === 'blocked' ? 'destructive' : 'info'
                      }
                    >
                      {row.waf_action === 'blocked'
                        ? td('blocked')
                        : row.waf_action === 'observed'
                          ? td('observed')
                          : td('hits')}
                    </StatusBadge>
                    {row.detection_count > 0 && (
                      <span>
                        {t('matches', { n: row.detection_count })}
                        {row.detections_truncated ? '+' : ''}
                      </span>
                    )}
                  </div>
                  <p className='font-mono break-all'>
                    {row.http_method} {row.host}
                    {row.path}
                  </p>
                  {row.request_id && (
                    <Link
                      className='text-primary hover:underline'
                      href={requestHref(scope, row.request_id)}
                    >
                      {t('request')} →
                    </Link>
                  )}
                </div>
              </li>
            ))}
          </ol>
        )}
      </section>
    </div>
  );
}
