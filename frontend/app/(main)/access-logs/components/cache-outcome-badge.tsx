import { useTranslations } from 'next-intl';
import type { AccessLogItem } from '@/lib/services/openflare';
import { Badge } from '@/components/ui/badge';
import { cacheOutcomeLabel, resolveCacheOutcome } from './access-log-utils';

export function CacheOutcomeBadge({
  item,
  detail = false,
}: {
  item: AccessLogItem;
  detail?: boolean;
}) {
  const { cache_status: status, cache_reason: reason } = item;
  const t = useTranslations('accessLogs');
  const outcome = resolveCacheOutcome(status);
  const key = `cacheReason.${reason}` as const;
  const explanation =
    outcome === 'uncached' && reason && t.has(key) ? t(key) : undefined;
  const badge = (
    <Badge
      variant={
        outcome === 'hit'
          ? 'default'
          : outcome === 'origin'
            ? 'secondary'
            : 'outline'
      }
      className='text-[10px]'
      title={explanation || status || undefined}
    >
      {cacheOutcomeLabel(outcome, t)}
    </Badge>
  );
  if (!detail || !explanation) return badge;
  return (
    <span className='inline-flex flex-wrap items-center gap-1.5'>
      {badge}
      <span
        data-testid='cache-reason'
        className='text-xs text-muted-foreground'
      >
        {explanation}
      </span>
    </span>
  );
}
