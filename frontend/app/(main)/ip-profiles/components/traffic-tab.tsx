import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import {
  ErrorInline,
  EmptyInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { TrendChart } from '@/components/data/trend-chart';
import {
  AccessLogService,
  type IPProfileStats,
} from '@/lib/services/openflare';
import { formatBytes } from '@/lib/utils/metrics';
import type { ProfileScope } from './profile-scope';

function Rankings({
  values,
  total,
  title,
}: {
  values: IPProfileStats['top_paths'];
  total: number;
  title: string;
}) {
  const t = useTranslations('ipProfiles');
  const fmt = useFormatter();
  return (
    <section className='min-w-0 space-y-2'>
      <div className='flex justify-between gap-2 text-xs'>
        <h4 className='font-medium'>{title}</h4>
        <span className='text-muted-foreground'>
          {t('requestsCount')} / {t('share')}
        </span>
      </div>
      {values.length ? (
        <ul className='space-y-2 text-xs'>
          {values.map((row) => (
            <li key={row.value} className='flex justify-between gap-3'>
              <span className='truncate font-mono' title={row.value}>
                {row.value}
              </span>
              <span className='whitespace-nowrap tabular-nums'>
                {fmt.number(row.requests)} /{' '}
                {fmt.number(row.requests / total, {
                  style: 'percent',
                  maximumFractionDigits: 1,
                })}
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <EmptyInline message={t('emptyRank')} />
      )}
    </section>
  );
}
export function TrafficTab({ scope }: { scope: ProfileScope }) {
  const t = useTranslations('ipProfiles');
  const td = useTranslations('requestDesk');
  const fmt = useFormatter();
  const filters = {
    remote_addr: scope.row.remote_addr,
    hours: scope.hours,
    until: scope.until,
    waf_action: scope.action,
  };
  const result = useQuery({
    queryKey: ['openflare', 'access-logs', 'ip-profile-stats', filters],
    queryFn: () => AccessLogService.ipStats(filters),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  if (result.isPending) return <LoadingStateWithBorder title={td('loading')} />;
  if (result.error)
    return (
      <ErrorInline
        message={td('loadFailed')}
        onRetry={() => void result.refetch()}
      />
    );
  const s = result.data;
  if (!s.requests) return <EmptyInline message={t('missing')} />;
  const metrics = [
    ['requestsCount', fmt.number(s.requests)],
    ['in', formatBytes(s.bytes_in)],
    ['hosts', fmt.number(s.unique_hosts)],
    ['errors', fmt.number(s.server_errors)],
    ['out', formatBytes(s.bytes_out)],
    ['paths', fmt.number(s.unique_paths)],
  ] as const;
  return (
    <div className='space-y-4 min-w-0'>
      <section>
        <h3 className='text-sm font-semibold mb-2'>{t('totals')}</h3>
        <dl className='grid grid-cols-2 sm:grid-cols-3 gap-3'>
          {metrics.map(([k, v]) => (
            <div key={k}>
              <dt className='text-xs text-muted-foreground'>{t(k)}</dt>
              <dd className='font-medium tabular-nums break-words'>{v}</dd>
            </div>
          ))}
        </dl>
      </section>
      <section className='pt-3 border-t border-dashed'>
        <h3 className='text-sm font-semibold'>{t('trend')}</h3>
        <TrendChart
          height={160}
          showSummary={false}
          labels={s.trend.map((p) =>
            fmt.dateTime(
              new Date(p.at),
              scope.hours > 24
                ? {
                    month: '2-digit',
                    day: '2-digit',
                    hour: '2-digit',
                    minute: '2-digit',
                  }
                : { timeStyle: 'short' },
            ),
          )}
          series={[
            {
              label: t('requestsCount'),
              variant: 'line',
              values: s.trend.map((p) => p.requests),
            },
          ]}
        />
      </section>
      <section className='pt-3 border-t border-dashed'>
        <h3 className='text-sm font-semibold mb-3'>{t('distribution')}</h3>
        <div className='@container'>
          <div className='grid @lg:grid-cols-2 gap-4'>
            <Rankings
              values={s.top_paths}
              total={s.requests}
              title={t('topPaths')}
            />
            <Rankings
              values={s.top_hosts}
              total={s.requests}
              title={t('topHosts')}
            />
          </div>
        </div>
      </section>
    </div>
  );
}
