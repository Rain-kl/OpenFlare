import { useTableEnd } from '@/hooks/use-table-end';
import { useTranslations, useFormatter } from 'next-intl';
import { ChevronRight } from 'lucide-react';
import {
  ErrorInline,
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
import { ProfileScore } from './profile-score';
import { Button } from '@/components/ui/button';
import { formatBytes } from '@/lib/utils/metrics';
import type { IPProfilePage } from '@/lib/services/openflare';

function abbreviateRequestCount(
  count: number,
  fmt: ReturnType<typeof useFormatter>,
) {
  // Promote a unit as soon as rounding to one decimal would display 1,000.
  const options = { maximumFractionDigits: 1 };
  if (count >= 999_950_000)
    return `${fmt.number(count / 1_000_000_000, options)}b`;
  if (count >= 999_950) return `${fmt.number(count / 1_000_000, options)}m`;
  return `${fmt.number(count / 1_000, options)}k`;
}

type Props = {
  pages: IPProfilePage[];
  active?: string;
  select: (ip: string) => void;
  onVisiblePage: (page: number) => void;
  more: boolean;
  loading: boolean;
  failed: boolean;
  load: () => void;
};
export function ProfileList({
  pages,
  active,
  select,
  onVisiblePage,
  more,
  loading,
  failed,
  load,
}: Props) {
  const t = useTranslations('ipProfiles');
  const td = useTranslations('requestDesk');
  const fmt = useFormatter();
  const { scroll, sentinel } = useTableEnd(more && !loading && !failed, load);
  const seen = new Set<string>();
  return (
    <DataTableFrame
      className='min-h-0 min-w-0 gap-2'
      frameClassName='flex min-h-0 flex-1 flex-col'
      toolbar={
        <>
          <h2 className='text-sm font-semibold'>{t('list')}</h2>
          <span className='text-xs text-muted-foreground'>
            {t('total', { n: pages[0].total_ip })}
          </span>
        </>
      }
      footer={
        <>
          <span className='text-xs text-muted-foreground flex-1 min-w-44'>
            {t('hint')}
          </span>
          {loading && (
            <span role='status' className='text-xs text-muted-foreground'>
              {td('loading')}
            </span>
          )}
          {failed ? (
            <ErrorInline message={t('failed')} onRetry={load} />
          ) : (
            more &&
            typeof IntersectionObserver === 'undefined' && (
              <Button
                size='sm'
                variant='outline'
                onClick={load}
                disabled={loading}
              >
                {td('next')}
              </Button>
            )
          )}
        </>
      }
    >
      <Table
        containerProps={{
          ref: scroll,
          role: 'region',
          'aria-label': t('list'),
          tabIndex: 0,
          className: 'min-h-0 flex-1 overflow-auto overscroll-contain',
          onScroll: ({ currentTarget }) => {
            const table = currentTarget.querySelector('table');
            if (!table) return;
            const top =
              currentTarget.getBoundingClientRect().top +
              (table.tHead?.offsetHeight ?? 0);
            for (const group of table.tBodies) {
              if (
                group.dataset.page !== undefined &&
                group.getBoundingClientRect().bottom > top
              ) {
                onVisiblePage(Number(group.dataset.page));
                break;
              }
            }
          },
        }}
      >
        <TableHeader className='sticky top-0 z-10 bg-background'>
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
        {pages.map((data, index) => (
          <TableBody key={data.page} data-page={index}>
            {data.items.map((row) => {
              const ip = row.remote_addr;
              if (seen.has(ip)) return null;
              seen.add(ip);
              const a = row.assessment;
              const selected = active === ip;
              const ratio = row.success_ratio;
              const requests = fmt.number(row.total_requests);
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
                    <ProfileScore assessment={a} />
                  </TableCell>
                  <TableCell>
                    {row.total_requests > 10_000 ? (
                      <span title={requests}>
                        <span aria-hidden='true'>
                          {abbreviateRequestCount(row.total_requests, fmt)}
                        </span>
                        <span className='sr-only'>{requests}</span>
                      </span>
                    ) : (
                      requests
                    )}
                    {' / '}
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
        ))}
        {more && !failed && (
          <TableBody aria-hidden='true'>
            <TableRow ref={sentinel}>
              <TableCell colSpan={6} className='h-px p-0' />
            </TableRow>
          </TableBody>
        )}
      </Table>
    </DataTableFrame>
  );
}
