import { useTranslations } from 'next-intl';
import { Badge } from '@/components/ui/badge';
import { cacheOutcomeLabel, resolveCacheOutcome } from './access-log-utils';

export function CacheOutcomeBadge({ status }: { status: string }) {
  const t = useTranslations('accessLogs');
  const outcome = resolveCacheOutcome(status);
  return (
    <Badge
      variant={
        outcome === 'hit'
          ? 'default'
          : outcome === 'origin'
            ? 'secondary'
            : 'outline'
      }
      className='text-[10px]'
      title={status || undefined}
    >
      {cacheOutcomeLabel(outcome, t)}
    </Badge>
  );
}
