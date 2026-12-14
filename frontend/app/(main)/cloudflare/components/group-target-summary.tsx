'use client';

import { useTranslations } from 'next-intl';

import { Sensitive } from '@/components/common';
import type { CloudflareGroup } from '@/lib/services/openflare';

export function GroupTargetSummary({
  group,
  className,
}: {
  group: CloudflareGroup;
  className?: string;
}) {
  const t = useTranslations('cloudflare');

  if (group.target_mode === 'smartdns') {
    return (
      <p className={className}>
        {t('smartdnsTargetSummary', {
          policy:
            group.smartdns_policy_name || `#${group.smartdns_policy_id ?? '-'}`,
          host:
            group.smartdns_target_host ||
            group.record_content ||
            t('smartdnsAutoHost'),
        })}
      </p>
    );
  }

  if (group.target_mode === 'custom') {
    return (
      <p className={className}>
        {t.rich('customTargetSummary', {
          type: group.record_type,
          content: group.record_content,
          sensitive: (chunks) => (
            <Sensitive className='font-mono tabular-nums'>{chunks}</Sensitive>
          ),
        })}
      </p>
    );
  }

  return (
    <p className={className}>
      {t.rich('activeNode', {
        name: group.active_node.name,
        ip: group.active_node.ip,
        sensitive: (chunks) => (
          <Sensitive className='font-mono tabular-nums'>{chunks}</Sensitive>
        ),
      })}
    </p>
  );
}
