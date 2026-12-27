import { useTranslations } from 'next-intl';
import type { AccessLogItem } from '@/lib/services/openflare';

export function RequestFailureSummary({ item }: { item: AccessLogItem }) {
  const t = useTranslations('requestDesk.failure');
  if (item.status_code < 500 || item.status_code >= 600) return null;
  const failure = item.failure;
  const reason = failure?.reason;
  return (
    <dl
      data-testid='request-failure'
      className='col-span-full flex min-w-0 flex-wrap gap-x-6 gap-y-2 border-b border-dashed pb-3 text-sm [overflow-wrap:anywhere]'
    >
      <div className='min-w-0'>
        <dt className='text-xs text-muted-foreground'>{t('reason')}</dt>
        <dd className='font-medium text-destructive'>
          {reason && t.has(reason) ? t(reason) : t('unknown')}
        </dd>
      </div>
      {failure?.origin && (
        <div className='min-w-0'>
          <dt className='text-xs text-muted-foreground'>{t('origin')}</dt>
          <dd className='font-mono'>{failure.origin}</dd>
        </div>
      )}
      {failure?.attempts != null && (
        <div>
          <dt className='text-xs text-muted-foreground'>{t('attempts')}</dt>
          <dd className='tabular-nums'>{failure.attempts}</dd>
        </div>
      )}
    </dl>
  );
}
