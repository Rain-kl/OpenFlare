'use client';

import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import {
  AlertCircle,
  Calendar,
  KeyRound,
  Pencil,
  RefreshCw,
  X,
} from 'lucide-react';
import { StatusBadge } from '@/components/common';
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
import { cn } from '@/lib/utils';
import { keyLabel, stateTone, type CertificateInfo } from './certificate-model';

export type CertificateActions = {
  onView: (cert: TlsCertificateListItem) => void;
  onEdit: (cert: TlsCertificateListItem) => void;
  onRenew: (cert: TlsCertificateListItem) => void;
  onToggleAutoRenew: (cert: TlsCertificateListItem, autoRenew: boolean) => void;
  onDelete: (cert: TlsCertificateListItem) => void;
  renewingId?: number;
  togglingAutoRenewId?: number;
};

export function CertificatePreview({
  cert,
  info,
  onView,
  onRenew,
  onEdit,
  onClose,
  renewingId,
}: {
  cert: TlsCertificateListItem;
  info: CertificateInfo;
  onClose: () => void;
} & Omit<
  CertificateActions,
  'onDelete' | 'onToggleAutoRenew' | 'togglingAutoRenewId'
>) {
  const t = useTranslations('certificates');
  const fmt = useFormatter();
  const acme = cert.provider === 'acme';
  const auto = acme && cert.auto_renew;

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

  const names = cert.dns_names ?? [];
  const dnsAccount = dns.data?.find((i) => i.id === cert.dns_account_id);
  const accountLabel =
    cert.acme_account_id > 0
      ? account.data?.id === cert.acme_account_id && account.data.email
        ? account.data.email
        : '#' + cert.acme_account_id
      : '';
  const algo = keyLabel(cert);
  const formatDate = (ts?: number) =>
    ts == null
      ? '—'
      : fmt.dateTime(new Date(ts), {
          year: 'numeric',
          month: '2-digit',
          day: '2-digit',
          hour: '2-digit',
          minute: '2-digit',
          hour12: false,
        });

  const rows: { label: string; value: string; mono?: boolean }[] = [
    {
      label: t('desk.sourceLabel'),
      value: acme ? t('desk.sourceShortAcme') : t('sourceUpload'),
    },
    { label: t('keyAlgorithm'), value: algo || '—' },
    { label: t('notBefore'), value: formatDate(info.start), mono: true },
    { label: t('notAfter'), value: formatDate(info.end), mono: true },
  ];

  if (acme && accountLabel) {
    rows.push({ label: t('desk.acmeAccount'), value: accountLabel });
  }
  if (acme && cert.dns_account_id > 0) {
    rows.push({
      label: t('dnsAccount'),
      value: dnsAccount?.name || '#' + cert.dns_account_id,
    });
  }
  if (cert.remark) {
    rows.push({ label: t('remark'), value: cert.remark });
  }

  const hasError = info.state === 'failed' && Boolean(cert.apply_message);

  return (
    <section
      aria-label={t('desk.detailTitle')}
      data-testid='cert-detail-panel'
      className='flex min-w-0 flex-col gap-5 rounded-lg border border-dashed bg-card p-5'
    >
      <div className='flex items-center justify-between gap-2'>
        <h2 className='text-sm font-semibold text-foreground'>
          {t('desk.detailTitle')}
        </h2>
        <Button
          variant='ghost'
          size='icon-sm'
          aria-label={t('close')}
          data-testid='cert-detail-close'
          className='text-muted-foreground hover:text-foreground'
          onClick={onClose}
        >
          <X className='size-4' aria-hidden='true' />
        </Button>
      </div>

      <div className='flex flex-wrap items-center gap-2.5'>
        <h3 className='break-all text-xl font-semibold tracking-tight text-foreground'>
          {cert.name}
        </h3>
        <StatusBadge dot tone={stateTone[info.state]}>
          {t('desk.states.' + info.state)}
        </StatusBadge>
      </div>

      <div className={cn('grid gap-2', acme ? 'grid-cols-2' : 'grid-cols-1')}>
        {acme ? (
          <Button
            variant='outline'
            size='sm'
            disabled={renewingId != null || cert.apply_status === 'applying'}
            onClick={() => onRenew(cert)}
          >
            <RefreshCw
              className={cn(
                'size-3.5',
                renewingId === cert.id && 'animate-spin',
              )}
              aria-hidden='true'
            />
            {t('desk.renewNow')}
          </Button>
        ) : null}
        <Button variant='outline' size='sm' onClick={() => onEdit(cert)}>
          <Pencil className='size-3.5' aria-hidden='true' />
          {t('edit')}
        </Button>
      </div>

      <dl className='space-y-3 border-t border-dashed pt-4 text-xs'>
        {rows.map((row) => (
          <div
            key={row.label}
            className='flex items-baseline justify-between gap-4'
          >
            <dt className='shrink-0 text-muted-foreground'>{row.label}</dt>
            <dd
              className={cn(
                'min-w-0 break-words text-right text-foreground',
                row.mono && 'tabular-nums',
              )}
            >
              {row.value}
            </dd>
          </div>
        ))}
      </dl>

      <div className='space-y-2.5 border-t border-dashed pt-4'>
        <div className='flex items-baseline justify-between gap-2'>
          <h4 className='text-xs font-medium text-foreground'>
            {t('desk.coveredDomains', { n: names.length })}
          </h4>
          {meta.data?.linked_domains != null && meta.data.linked_domains > 0 ? (
            <span className='text-xs text-muted-foreground tabular-nums'>
              {t('desk.bound', { n: meta.data.linked_domains })}
            </span>
          ) : null}
        </div>
        {names.length ? (
          <div className='flex flex-wrap gap-1.5'>
            {names.map((name) => (
              <Badge
                key={name}
                variant='secondary'
                className='max-w-full whitespace-normal break-all font-normal'
              >
                {name}
              </Badge>
            ))}
          </div>
        ) : (
          <p className='text-xs text-muted-foreground'>{t('desk.noSan')}</p>
        )}
      </div>

      <div className='flex items-start gap-2.5 border-t border-dashed pt-4 text-xs'>
        {hasError ? (
          <AlertCircle
            className='mt-0.5 size-4 shrink-0 text-destructive'
            aria-hidden='true'
          />
        ) : (
          <Calendar
            className='mt-0.5 size-4 shrink-0 text-muted-foreground'
            aria-hidden='true'
          />
        )}
        <div className='min-w-0 space-y-1'>
          <div className='font-medium text-foreground'>
            {t('desk.renewalPlan')}
          </div>
          {hasError ? (
            <p className='break-words text-destructive'>{cert.apply_message}</p>
          ) : auto ? (
            <>
              <p className='text-muted-foreground'>
                {t('desk.autoRenewWindow')}
              </p>
              {info.end != null ? (
                <p className='tabular-nums text-muted-foreground'>
                  {t('desk.checkStartsAt', {
                    date: formatDate(info.end - 7 * 86_400_000),
                  })}
                </p>
              ) : null}
            </>
          ) : acme ? (
            <p className='text-muted-foreground'>{t('desk.autoOff')}</p>
          ) : (
            <p className='text-muted-foreground'>{t('desk.manualRenew')}</p>
          )}
        </div>
      </div>

      <Button variant='outline' className='w-full' onClick={() => onView(cert)}>
        <KeyRound className='size-4' aria-hidden='true' />
        {t('desk.viewPem')}
      </Button>
    </section>
  );
}
