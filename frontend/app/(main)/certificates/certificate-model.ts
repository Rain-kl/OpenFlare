import type { TlsCertificateListItem } from '@/lib/services/openflare';

export type CertificateState =
  | 'valid'
  | 'expiring'
  | 'expired'
  | 'scheduled'
  | 'applying'
  | 'renewing'
  | 'converting'
  | 'failed'
  | 'unknown';

const msPerDay = 86_400_000;
export function certDate(value?: string) {
  if (!value || value.startsWith('0001-')) return undefined;
  const time = Date.parse(value);
  return Number.isFinite(time) ? time : undefined;
}

export function certificateInfo(cert: TlsCertificateListItem, now: number) {
  const start = certDate(cert.not_before),
    end = certDate(cert.not_after);
  const days =
    end == null ? undefined : Math.max(0, Math.ceil((end - now) / msPerDay));
  const progress =
    start != null && end != null && end > start
      ? Math.max(0, Math.min(100, ((end - now) / (end - start)) * 100))
      : undefined;
  let state: CertificateState;
  if (cert.apply_status === 'error') state = 'failed';
  else if (cert.apply_status === 'applying')
    state =
      cert.provider === 'upload'
        ? 'converting'
        : end != null
          ? 'renewing'
          : 'applying';
  else if (end == null) state = 'unknown';
  else if (end <= now) state = 'expired';
  else if (start != null && start > now) state = 'scheduled';
  else state = end - now <= 30 * msPerDay ? 'expiring' : 'valid';
  return { start, end, days, progress, state };
}

export type CertificateInfo = ReturnType<typeof certificateInfo>;
// A currently held certificate can be near expiry even while its replacement is being issued.
export function matchesState(info: CertificateInfo, status: string) {
  return (
    status === 'all' ||
    (status === 'expiring'
      ? info.days != null && info.days > 0 && info.days <= 30
      : status === info.state)
  );
}

export const stateTone = {
  valid: 'success',
  expiring: 'warning',
  expired: 'destructive',
  scheduled: 'info',
  applying: 'info',
  renewing: 'info',
  converting: 'info',
  failed: 'destructive',
  unknown: 'neutral',
} as const;

export function keyLabel(cert: TlsCertificateListItem) {
  if (cert.leaf_key_algorithm) return cert.leaf_key_algorithm;
  if (cert.provider !== 'acme') return '';
  return (
    (
      {
        EC256: 'ECDSA P-256',
        EC384: 'ECDSA P-384',
        RSA2048: 'RSA 2048',
        RSA3072: 'RSA 3072',
        RSA4096: 'RSA 4096',
      } as Record<string, string>
    )[cert.key_algorithm] || cert.key_algorithm
  );
}
export function matchesSearch(cert: TlsCertificateListItem, query: string) {
  const q = query.trim().toLocaleLowerCase();
  return (
    !q ||
    [
      cert.name,
      cert.remark,
      cert.primary_domain,
      cert.other_domains,
      ...(cert.dns_names ?? []),
    ].some((v) => v?.toLocaleLowerCase().includes(q))
  );
}
