import { useTranslations, useFormatter } from 'next-intl';
import { ChevronRight } from 'lucide-react';
import {
  StatusBadge,
  DataTableFrame,
  ListActions,
  ListActionButton,
} from '@/components/common';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { Button } from '@/components/ui/button';
import { formatBytes } from '@/lib/utils/metrics';
import type { IPProfilePage } from '@/lib/services/openflare';

type Props = {
  data: IPProfilePage;
  active?: string;
  select: (ip: string) => void;
  change: (page: number) => void;
};
export function ProfileList({ data, active, select, change }: Props) {
  const t = useTranslations('ipProfiles');
  const td = useTranslations('requestDesk');
  const fmt = useFormatter();
  return (
    <DataTableFrame
      className='min-w-0'
      toolbar={
        <>
          <h2 className='text-sm font-semibold'>{t('list')}</h2>
          <span className='text-xs text-muted-foreground'>
            {t('total', { n: data.total_ip })}
          </span>
        </>
      }
      footer={
        <>
          <span className='text-xs text-muted-foreground flex-1 min-w-44'>
            {t('hint')}
          </span>
          <div className='flex gap-2 items-center'>
            <Button
              size='sm'
              variant='outline'
              disabled={data.page === 0}
              onClick={() => change(data.page - 1)}
            >
              {td('prev')}
            </Button>
            <span className='text-sm tabular-nums'>{data.page + 1}</span>
            <Button
              size='sm'
              variant='outline'
              disabled={!data.has_more || data.page >= 10000}
              onClick={() => change(data.page + 1)}
            >
              {td('next')}
            </Button>
          </div>
        </>
      }
    >
      <Table>
        <TableHeader>
          <TableRow>
            {(['address', 'risk', 'ratio', 'traffic', 'last'] as const).map(
              (k) => (
                <TableHead key={k}>{t(k)}</TableHead>
              ),
            )}
            <TableHead>
              <span className='sr-only'>{t('portrait')}</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {data.items.map((row) => {
            const ip = row.remote_addr;
            const a = row.assessment;
            const selected = active === ip;
            const ratio = row.success_ratio;
            return (
              <TableRow
                key={ip}
                aria-selected={selected}
                data-state={selected ? 'selected' : undefined}
                className='cursor-pointer tabular-nums'
                onClick={() => select(ip)}
              >
                <TableCell>
                  <span className='block max-w-44 whitespace-normal break-all font-mono text-xs'>
                    {ip}
                  </span>
                  <div
                    className='text-xs text-muted-foreground max-w-44 truncate'
                    title={row.region}
                  >
                    {row.region || '—'}
                  </div>
                </TableCell>
                <TableCell>
                  <StatusBadge
                    tone={a.status === 'scored' ? 'info' : 'neutral'}
                  >
                    {a.status === 'scored' && a.score !== null
                      ? a.score + ' · '
                      : ''}
                    {t(a.status)}
                  </StatusBadge>
                </TableCell>
                <TableCell>
                  {fmt.number(row.total_requests)} /{' '}
                  <span
                    className={
                      ratio === 1
                        ? 'text-success'
                        : ratio === 0
                          ? 'text-destructive'
                          : 'text-foreground'
                    }
                  >
                    {row.total_requests
                      ? fmt.number(ratio, {
                          style: 'percent',
                          maximumFractionDigits: 1,
                        })
                      : '—'}
                  </span>
                </TableCell>
                <TableCell className='text-xs'>
                  <div>↓ {formatBytes(row.bytes_received)}</div>
                  <div className='text-muted-foreground'>
                    ↑ {formatBytes(row.bytes_sent)}
                  </div>
                </TableCell>
                <TableCell className='text-xs'>
                  <time title={row.last_seen_at} dateTime={row.last_seen_at}>
                    {fmt.dateTime(new Date(row.last_seen_at), {
                      month: '2-digit',
                      day: '2-digit',
                    })}
                    <br />
                    {fmt.dateTime(new Date(row.last_seen_at), {
                      timeStyle: 'medium',
                    })}
                  </time>
                </TableCell>
                <TableCell>
                  <ListActions align='center' stopPropagation>
                    <ListActionButton
                      label={t('open', { ip })}
                      icon={ChevronRight}
                      onClick={() => select(ip)}
                    />
                  </ListActions>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </DataTableFrame>
  );
}
