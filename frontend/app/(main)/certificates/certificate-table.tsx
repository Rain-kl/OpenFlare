'use client';

import { useFormatter, useTranslations } from 'next-intl';
import {
  ArrowDown,
  ArrowUp,
  Eye,
  FileBadge,
  Pencil,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import {
  ListActionButton,
  ListActions,
  ListActionSwitch,
  StatusBadge,
} from '@/components/common';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type { TlsCertificateListItem } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';
import { keyLabel, stateTone, type CertificateInfo } from './certificate-model';
import type { CertificateActions } from './certificate-preview';

export type ExpirySortDir = 'asc' | 'desc';

export function CertificateTable({
  rows,
  selectedId,
  onChoose,
  sortDir,
  onToggleSort,
  now,
  ...actions
}: {
  rows: { cert: TlsCertificateListItem; info: CertificateInfo }[];
  selectedId?: number;
  onChoose: (id: number) => void;
  sortDir: ExpirySortDir;
  onToggleSort: () => void;
  now: number;
} & CertificateActions) {
  const t = useTranslations('certificates');
  const fmt = useFormatter();

  return (
    <Table aria-label={t('listTitle')} className='max-md:block'>
      <TableHeader className='max-md:sr-only'>
        <TableRow className='border-b border-dashed hover:bg-transparent'>
          <TableHead className='whitespace-nowrap text-xs font-medium text-muted-foreground'>
            {t('desk.columns.name')}
          </TableHead>
          <TableHead className='whitespace-nowrap text-xs font-medium text-muted-foreground'>
            {t('desk.columns.state')}
          </TableHead>
          <TableHead className='whitespace-nowrap text-xs font-medium text-muted-foreground'>
            <button
              type='button'
              onClick={onToggleSort}
              aria-label={t(
                sortDir === 'asc'
                  ? 'desk.sortExpiryDesc'
                  : 'desk.sortExpiryAsc',
              )}
              className='inline-flex items-center gap-1 rounded-sm hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring'
            >
              <span>{t('desk.columns.expiry')}</span>
              {sortDir === 'asc' ? (
                <ArrowUp className='size-3.5' aria-hidden='true' />
              ) : (
                <ArrowDown className='size-3.5' aria-hidden='true' />
              )}
            </button>
          </TableHead>
          <TableHead className='whitespace-nowrap text-xs font-medium text-muted-foreground'>
            {t('desk.columns.autoRenew')}
          </TableHead>
          <TableHead className='whitespace-nowrap text-center text-xs font-medium text-muted-foreground'>
            {t('desk.columns.actions')}
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody className='max-md:block'>
        {rows.map(({ cert, info }) => {
          const active = selectedId === cert.id;
          const algo = keyLabel(cert);
          const managed = cert.provider === 'acme';
          const sourceShort = managed
            ? t('desk.sourceShortAcme')
            : cert.provider === 'upload'
              ? t('sourceUpload')
              : cert.provider || '—';
          const subtitle = [sourceShort, algo].filter(Boolean).join(' · ');
          const switchDisabled =
            actions.togglingAutoRenewId === cert.id ||
            cert.apply_status === 'applying';
          const switchTooltip =
            cert.apply_status === 'applying'
              ? t('desk.autoRenewBusy')
              : cert.auto_renew
                ? t('desk.autoOn')
                : t('desk.autoOff');

          return (
            <TableRow
              key={cert.id}
              data-state={active ? 'selected' : undefined}
              data-testid={`cert-row-${cert.id}`}
              onClick={() => onChoose(cert.id)}
              className={cn(
                'cursor-pointer border-b border-dashed last:border-b-0 transition-colors hover:bg-muted/40 data-[state=selected]:bg-primary/5',
                'max-md:flex max-md:flex-wrap max-md:items-center max-md:gap-x-3 max-md:gap-y-2 max-md:px-4 max-md:py-3',
              )}
            >
              <TableCell
                className={cn(
                  'py-3.5 md:max-w-64 md:min-w-44 max-md:flex-1 max-md:p-0',
                  active && 'border-l-2 border-l-primary',
                )}
              >
                <button
                  type='button'
                  aria-pressed={active}
                  onClick={(e) => {
                    e.stopPropagation();
                    onChoose(cert.id);
                  }}
                  className='flex max-w-full items-center gap-3 rounded-sm text-start focus-visible:outline-2 focus-visible:outline-ring'
                >
                  <FileBadge
                    className={cn(
                      'size-4 shrink-0',
                      active ? 'text-primary' : 'text-muted-foreground',
                    )}
                    aria-hidden='true'
                  />
                  <span className='min-w-0'>
                    <strong
                      className='block truncate text-sm font-semibold text-foreground'
                      title={cert.name}
                    >
                      {cert.name}
                    </strong>
                    <span className='block truncate text-xs text-muted-foreground'>
                      {subtitle || '—'}
                    </span>
                  </span>
                </button>
              </TableCell>

              <TableCell className='py-3.5 max-md:p-0'>
                <StatusBadge dot tone={stateTone[info.state]}>
                  {t('desk.states.' + info.state)}
                </StatusBadge>
              </TableCell>

              <TableCell className='py-3.5 text-xs max-md:order-2 max-md:flex-1 max-md:p-0'>
                {info.end != null ? (
                  <div className='space-y-0.5'>
                    <div className='font-medium tabular-nums text-foreground'>
                      {fmt.dateTime(info.end, {
                        year: 'numeric',
                        month: '2-digit',
                        day: '2-digit',
                      })}
                    </div>
                    <div
                      className={cn(
                        'tabular-nums text-muted-foreground',
                        info.state === 'expired' && 'text-destructive',
                        info.state === 'expiring' && 'text-warning',
                      )}
                    >
                      {info.end <= now
                        ? t('desk.states.expired')
                        : t('desk.remaining', { n: info.days ?? 0 })}
                    </div>
                  </div>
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
                className='py-3.5 max-md:order-3 max-md:p-0'
                onClick={(e) => e.stopPropagation()}
              >
                {managed ? (
                  <ListActionSwitch
                    checked={cert.auto_renew}
                    disabled={switchDisabled}
                    tooltip={switchTooltip}
                    ariaLabel={t('desk.autoRenewLabel', { name: cert.name })}
                    onCheckedChange={(checked) =>
                      actions.onToggleAutoRenew(cert, checked)
                    }
                  />
                ) : (
                  <span className='text-xs text-muted-foreground'>—</span>
                )}
              </TableCell>

              <TableCell className='py-3.5 max-md:order-4 max-md:w-full max-md:p-0'>
                <ListActions align='center' stopPropagation>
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
                  {managed ? (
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
                  ) : null}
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
