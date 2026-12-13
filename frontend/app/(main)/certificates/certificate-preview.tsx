'use client';

import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import { Eye, Globe, Pencil, RefreshCw, ShieldCheck } from 'lucide-react';
import { KeyValueGrid, StatusBadge } from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  TlsCertificateService,
  type TlsCertificateListItem,
} from '@/lib/services/openflare';
import {
  DnsAccountService,
  dnsAccountsQueryKey,
} from '@/lib/services/openflare/dns-account.service';
import { stateTone, keyLabel, type CertificateInfo } from './certificate-model';

export type CertificateActions = {
  onView: (cert: TlsCertificateListItem) => void;
  onEdit: (cert: TlsCertificateListItem) => void;
  onRenew: (cert: TlsCertificateListItem) => void;
  onDelete: (cert: TlsCertificateListItem) => void;
  renewingId?: number;
};
export function CertificatePreview({
  cert,
  info,
  onView,
  onRenew,
  onEdit,
  renewingId,
}: { cert: TlsCertificateListItem; info: CertificateInfo } & Omit<
  CertificateActions,
  'onDelete'
>) {
  const t = useTranslations('certificates'),
    fmt = useFormatter(),
    acme = cert.provider === 'acme',
    auto = acme && cert.auto_renew;
  const meta = useQuery({
    queryKey: ['openflare', 'tls-certificates', 'detail', cert.id],
    queryFn: () => TlsCertificateService.getById(cert.id),
    staleTime: 60_000,
  });
  const account = useQuery({
    queryKey: ['openflare', 'acme-accounts', 'default'],
    queryFn: () => TlsCertificateService.getDefaultAcmeAccount(),
    enabled: acme && cert.acme_account_id > 0,
    staleTime: 60_000,
    retry: false,
  });
  const dns = useQuery({
    queryKey: dnsAccountsQueryKey,
    queryFn: () => DnsAccountService.list(),
    enabled: acme && cert.dns_account_id > 0,
    staleTime: 60_000,
    retry: false,
  });
  const names = cert.dns_names ?? [],
    dnsAccount = dns.data?.find((i) => i.id === cert.dns_account_id);
  const accountLabel =
    cert.acme_account_id > 0
      ? account.data?.id === cert.acme_account_id && account.data.email
        ? account.data.email
        : '#' + cert.acme_account_id
      : '—';
  const date = (ts?: number) =>
    ts == null
      ? '—'
      : fmt.dateTime(new Date(ts), { dateStyle: 'medium', timeStyle: 'short' });
  const note =
    cert.apply_message ||
    (auto && info.end != null
      ? t('desk.eligibleFrom', { date: date(info.end - 7 * 86_400_000) })
      : '');
  return (
    <section
      aria-label={t('desk.preview')}
      className='min-w-0 rounded-lg border border-dashed bg-card'
    >
      <header className='flex flex-wrap items-center justify-between gap-3 border-b px-4 py-3'>
        <div className='flex flex-wrap items-center gap-2'>
          <h2 className='break-all text-sm font-semibold'>{cert.name}</h2>
          <StatusBadge tone={stateTone[info.state]} dot>
            {t('desk.states.' + info.state)}
          </StatusBadge>
          <Badge variant='outline'>
            {acme
              ? t(auto ? 'desk.autoOn' : 'desk.autoOff')
              : t('sourceUpload')}
          </Badge>
          {keyLabel(cert) && (
            <Badge variant='secondary'>{keyLabel(cert)}</Badge>
          )}
        </div>
        <div className='flex flex-wrap gap-1.5'>
          <Button variant='outline' size='sm' onClick={() => onView(cert)}>
            <Eye />
            {t('desk.viewPem')}
          </Button>
          {acme && (
            <Button
              variant='outline'
              size='sm'
              disabled={renewingId != null || cert.apply_status === 'applying'}
              onClick={() => onRenew(cert)}
            >
              <RefreshCw />
              {t('renew')}
            </Button>
          )}
          <Button variant='outline' size='sm' onClick={() => onEdit(cert)}>
            <Pencil />
            {t('edit')}
          </Button>
        </div>
      </header>
      <div className='grid min-w-0 gap-4 p-4 lg:grid-cols-[1.1fr_1fr]'>
        <KeyValueGrid
          columns={2}
          compact
          dashed={false}
          items={[
            { label: t('notBefore'), value: date(info.start) },
            { label: t('notAfter'), value: date(info.end) },
            { label: t('desk.acmeAccount'), value: acme ? accountLabel : '—' },
            {
              label: t('dnsAccount'),
              value: acme
                ? dnsAccount?.name ||
                  (cert.dns_account_id ? '#' + cert.dns_account_id : '—')
                : '—',
            },
            {
              label: t('desk.renewalPolicy'),
              value: auto
                ? t('desk.window')
                : acme
                  ? t('desk.autoOff')
                  : t('desk.manualRenew'),
            },
            { label: t('remark'), value: cert.remark || '—' },
          ]}
        />
        <div className='min-w-0 border-t pt-3 lg:border-t-0 lg:border-l lg:pt-0 lg:pl-5'>
          <div className='flex items-baseline justify-between gap-2 text-xs'>
            <h3 className='font-semibold'>
              {t('desk.san', { n: names.length })}
            </h3>
            {meta.data?.linked_domains != null && (
              <span className='text-muted-foreground'>
                {t('desk.bound', { n: meta.data.linked_domains })}
              </span>
            )}
          </div>
          <div className='mt-3 flex flex-wrap gap-1.5'>
            {names.length ? (
              names.map((n) => (
                <Badge
                  key={n}
                  variant='outline'
                  className='max-w-full whitespace-normal break-all'
                >
                  <Globe />
                  {n}
                </Badge>
              ))
            ) : (
              <span className='text-xs text-muted-foreground'>
                {t('desk.noSan')}
              </span>
            )}
          </div>
          {note && (
            <div className='mt-4 flex items-start gap-2 rounded-md bg-muted/50 p-2 text-xs text-muted-foreground'>
              <ShieldCheck aria-hidden className='size-4 shrink-0' />
              <span className='break-words'>{note}</span>
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
