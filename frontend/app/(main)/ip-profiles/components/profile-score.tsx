import { useTranslations } from 'next-intl';
import type { IPProfile } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

// -1 is display-only: the API and exported records retain their original assessment.
export function ProfileScore({
  assessment,
  large = false,
}: {
  assessment: IPProfile['assessment'];
  large?: boolean;
}) {
  const t = useTranslations('ipProfiles');
  const value =
    assessment.status === 'scored' && assessment.score !== null
      ? assessment.score
      : -1;
  const color =
    value < 0
      ? 'text-muted-foreground'
      : value < 30
        ? 'text-success'
        : value <= 60
          ? 'text-info'
          : value <= 75
            ? 'text-orange-700 dark:text-orange-400'
            : 'text-destructive';
  return (
    <span
      title={value < 0 ? t(assessment.status) : t('score')}
      className={cn(
        'tabular-nums font-semibold',
        color,
        large ? 'text-2xl' : 'text-sm',
      )}
    >
      {value}
    </span>
  );
}
