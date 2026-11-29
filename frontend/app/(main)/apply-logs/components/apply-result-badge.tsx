'use client';

import { useTranslations } from 'next-intl';

import { StatusBadge, type StatusTone } from '@/components/common';

const RESULT_TONE_MAP: Record<
  string,
  { tone: StatusTone; labelKey: 'success' | 'warning' | 'failed' }
> = {
  success: { tone: 'success', labelKey: 'success' },
  warning: { tone: 'warning', labelKey: 'warning' },
};

export function ApplyResultBadge({ result }: { result: string }) {
  const t = useTranslations('applyLogs');
  const meta = RESULT_TONE_MAP[result] ?? {
    tone: 'destructive' as const,
    labelKey: 'failed' as const,
  };

  return (
    <StatusBadge
      tone={meta.tone}
      dot
      className='rounded-full px-2 py-0 text-[10px]'
    >
      {t(meta.labelKey)}
    </StatusBadge>
  );
}
