import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import { ChartLine } from 'lucide-react';
import {
  EmptyInline,
  ErrorInline,
  LoadingState,
  SectionCard,
} from '@/components/common';
import { TrendChart } from '@/components/data/trend-chart';
import { Button } from '@/components/ui/button';
import { AccessLogService } from '@/lib/services/openflare';

export function AssessmentTrend() {
  const t = useTranslations('intelligence'),
    td = useTranslations('requestDesk'),
    fmt = useFormatter();
  const [hours, setHours] = useState<1 | 6 | 24>(1);
  const result = useQuery({
    queryKey: ['openflare', 'assessment-trend', hours],
    queryFn: () => AccessLogService.assessmentTrend(hours),
    refetchInterval: 60000,
    staleTime: 60000,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const points = result.data;
  return (
    <SectionCard
      title={t('trendTitle')}
      description={t('trendScope')}
      icon={ChartLine}
      action={
        <div
          role='group'
          aria-label={td('time')}
          className='flex flex-wrap gap-1'
        >
          {([1, 6, 24] as const).map((n) => (
            <Button
              size='xs'
              key={n}
              variant={hours === n ? 'secondary' : 'ghost'}
              aria-pressed={n === hours}
              onClick={() => setHours(n)}
            >
              {td('hours', { n })}
            </Button>
          ))}
        </div>
      }
    >
      {result.isPending ? (
        <LoadingState title={td('loading')} />
      ) : result.error ? (
        <ErrorInline
          message={td('loadFailed')}
          onRetry={() => void result.refetch()}
        />
      ) : points?.some((p) => p.ips !== null) ? (
        <TrendChart
          height={180}
          showSummary={false}
          labels={points.map((p) =>
            fmt.dateTime(new Date(p.at), {
              hour: '2-digit',
              minute: '2-digit',
              hourCycle: 'h23',
            }),
          )}
          series={[
            {
              label: t('trendTitle'),
              values: points.map((p) => p.ips),
              variant: 'line',
            },
          ]}
        />
      ) : (
        <EmptyInline message={t('trendEmpty')} />
      )}
    </SectionCard>
  );
}
