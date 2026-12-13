'use client';
import { useFormatter, useTranslations } from 'next-intl';
import { Eye, Pencil, RefreshCw, Trash2 } from 'lucide-react';
import {
  ListActionButton,
  ListActions,
  StatusBadge,
} from '@/components/common';
import { cn } from '@/lib/utils';
import type { TlsCertificateListItem } from '@/lib/services/openflare';
import { keyLabel, stateTone, type CertificateInfo } from './certificate-model';
import type { CertificateActions } from './certificate-preview';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
export function CertificateTable({
  rows,
  selectedId,
  onChoose,
  now,
  ...actions
}: {
  rows: { cert: TlsCertificateListItem; info: CertificateInfo }[];
  selectedId?: number;
  onChoose: (id: number) => void;
  now: number;
} & CertificateActions) {
  const t = useTranslations('certificates'),
    fmt = useFormatter();
  return (
    <Table aria-label={t('listTitle')} className='max-md:block'>
      <TableHeader className='bg-muted/40 max-md:sr-only'>
        <TableRow>
          {['domain', 'state', 'source', 'remaining', 'remark', 'actions'].map(
            (k) => (
              <TableHead key={k} className='text-xs'>
                {t('desk.columns.' + k)}
              </TableHead>
            ),
          )}
        </TableRow>
      </TableHeader>
      <TableBody className='max-md:block'>
        {rows.map(({ cert, info }) => {
          const active = selectedId === cert.id,
            names = cert.dns_names ?? [],
            algo = keyLabel(cert),
            managed = cert.provider === 'acme';
          const sourceName = managed
            ? t('sourceAcme')
            : cert.provider === 'upload'
              ? t('sourceUpload')
              : cert.provider || '—';
          const sub =
            cert.apply_status === 'error'
              ? t('desk.states.failed')
              : cert.apply_status === 'applying'
                ? t('desk.states.' + info.state)
                : managed
                  ? t(cert.auto_renew ? 'desk.autoOn' : 'desk.autoOff')
                  : t('desk.manualRenew');
          return (
            <TableRow
              key={cert.id}
              data-state={active ? 'selected' : undefined}
              onClick={() => onChoose(cert.id)}
              className='cursor-pointer data-[state=selected]:bg-primary/5 max-md:flex max-md:flex-wrap max-md:items-center max-md:gap-x-2 max-md:px-3 max-md:py-2 [&>td]:px-2 [&>td]:py-2 max-md:[&>td]:px-0 max-md:[&>td]:py-1'
            >
              <TableCell className='max-md:flex-1 md:max-w-56'>
                <button
                  type='button'
                  aria-pressed={active}
                  className='flex max-w-full items-center gap-2 rounded-sm text-start focus-visible:outline-2 focus-visible:outline-ring'
                  onClick={() => onChoose(cert.id)}
                >
                  <span
                    aria-hidden
                    className={cn(
                      'flex size-3.5 shrink-0 items-center justify-center rounded-full border',
                      active && 'border-primary',
                    )}
                  >
                    {active && (
                      <span className='size-1.5 rounded-full bg-primary' />
                    )}
                  </span>
                  <span className='min-w-0'>
                    <strong
                      className='block truncate text-sm'
                      title={cert.name}
                    >
                      {cert.name}
                    </strong>
                    <span className='block truncate text-xs text-muted-foreground'>
                      {[
                        names[0] || cert.primary_domain || '',
                        names.length > 1 ? '+' + (names.length - 1) : '',
                        algo,
                      ]
                        .filter(Boolean)
                        .join(' · ') || '—'}
                    </span>
                  </span>
                </button>
              </TableCell>
              <TableCell>
                <StatusBadge dot tone={stateTone[info.state]}>
                  {t('desk.states.' + info.state)}
                </StatusBadge>
              </TableCell>
              <TableCell className='text-xs max-md:order-2 max-md:w-[45%]'>
                <span className='block font-medium'>{sourceName}</span>
                <span
                  className={cn(
                    'block text-muted-foreground',
                    info.state === 'failed' && 'text-destructive',
                    info.state === 'applying' || info.state === 'renewing'
                      ? 'text-info'
                      : '',
                    managed &&
                      cert.auto_renew &&
                      info.state === 'valid' &&
                      'text-success',
                  )}
                >
                  {sub}
                </span>
              </TableCell>
              <TableCell className='max-w-56 min-w-28 whitespace-normal text-xs max-md:order-3 max-md:flex-1'>
                {info.end != null ? (
                  <>
                    <div className='flex flex-wrap items-baseline gap-x-2'>
                      <span
                        className={cn(
                          'font-medium',
                          info.state === 'expired' && 'text-destructive',
                          info.state === 'expiring' && 'text-warning',
                        )}
                      >
                        {info.end <= now
                          ? t('desk.states.expired')
                          : t('desk.days', { n: info.days ?? 0 })}
                      </span>
                      <span className='text-muted-foreground'>
                        {fmt.dateTime(info.end, {
                          year: 'numeric',
                          month: '2-digit',
                          day: '2-digit',
                        })}
                      </span>
                    </div>
                    {info.progress != null && (
                      <div
                        aria-hidden
                        className='mt-1 h-1 max-w-44 overflow-hidden rounded-full bg-muted'
                      >
                        <div
                          className={cn(
                            'h-full rounded-full bg-success',
                            info.state === 'expiring' && 'bg-warning',
                            info.state === 'renewing' && 'bg-info',
                            info.state === 'failed' && 'bg-destructive',
                          )}
                          style={{ width: info.progress + '%' }}
                        />
                      </div>
                    )}
                  </>
                ) : (
                  <span
                    className={cn(
                      'line-clamp-2 break-words',
                      info.state === 'failed'
                        ? 'text-destructive'
                        : 'text-muted-foreground',
                    )}
                  >
                    {cert.apply_message || '—'}
                  </span>
                )}
              </TableCell>
              <TableCell
                className='max-w-44 truncate text-xs text-muted-foreground max-md:hidden'
                title={cert.remark}
              >
                {cert.remark || '—'}
              </TableCell>
              <TableCell className='max-md:order-4 max-md:w-full'>
                <ListActions align='end' stopPropagation>
                  <ListActionButton
                    icon={Eye}
                    label={t('desk.viewPem')}
                    onClick={() => actions.onView(cert)}
                  />
                  <ListActionButton
                    icon={Pencil}
                    label={t('edit')}
                    onClick={() => actions.onEdit(cert)}
                  />
                  {managed && (
                    <ListActionButton
                      icon={RefreshCw}
                      label={t('renew')}
                      loading={actions.renewingId === cert.id}
                      disabled={
                        actions.renewingId != null ||
                        cert.apply_status === 'applying'
                      }
                      onClick={() => actions.onRenew(cert)}
                    />
                  )}
                  <ListActionButton
                    icon={Trash2}
                    label={t('deleteCert')}
                    tone='destructive'
                    onClick={() => actions.onDelete(cert)}
                  />
                </ListActions>
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}
