'use client';

import { useState } from 'react';
import Link from 'next/link';
import { Trash2 } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import {
  DataTableFrame,
  ListActionButton,
  ListActions,
  EmptyInline,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { type WAFIPGroup } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';
import { formatIPGroupBanRemaining } from '@/lib/utils/ip-group';
import { addressBits } from '@/lib/utils/ip-profile';

const pageSize = 10;

export function MemberTable({
  ips,
  group,
  preview = false,
  onRemove,
}: {
  ips: string[];
  group?: WAFIPGroup;
  preview?: boolean;
  onRemove?: (ips: string[]) => void;
}) {
  const t = useTranslations('ipGroups');
  const profile = useTranslations('ipProfiles');
  const common = useTranslations('common');
  const fmt = useFormatter();
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState<string[]>([]);
  const risk = group?.builtin_key === 'high_risk';
  const auto = group?.type === 'automatic';
  const ttl = Number(group?.auto_config.ttl ?? -1);
  const meta = new Map(group?.ext_ips?.map((e) => [e.ip, e]));
  const term = search.trim().toLowerCase();
  const filtered = term
    ? ips.filter((ip) => ip.toLowerCase().includes(term))
    : ips;
  const last = Math.max(0, Math.ceil(filtered.length / pageSize) - 1);
  const current = Math.min(page, last);
  const start = current * pageSize;
  const rows = filtered.slice(start, start + (preview ? 5 : pageSize));
  const checked = rows.filter((ip) => selected.includes(ip));
  const changePage = (value: number) => {
    setPage(value);
    setSelected([]);
  };
  const remove = (items: string[]) => {
    onRemove?.(items);
    setSelected([]);
  };
  return (
    <DataTableFrame
      className='min-w-0 gap-2'
      toolbar={
        <div className='flex w-full items-center justify-between gap-2 flex-wrap'>
          <h3 className='text-sm font-semibold'>
            {t('intel.members', { count: filtered.length })}
          </h3>
          {!preview && (
            <SearchInput
              value={search}
              containerClassName='sm:w-48'
              placeholder={t('viewDialog.searchPlaceholder')}
              aria-label={t('viewDialog.searchPlaceholder')}
              onKeyDown={(event) => {
                if (event.key === 'Enter') event.preventDefault();
              }}
              onValueChange={(value) => {
                setSearch(value);
                changePage(0);
              }}
            />
          )}
          {onRemove && checked.length > 0 && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => remove(checked)}
            >
              {t('intel.removeSelected', { count: checked.length })}
            </Button>
          )}
        </div>
      }
      footer={
        !preview &&
        last > 0 && (
          <>
            <span className='tabular-nums text-xs text-muted-foreground'>
              {start + 1}–{start + rows.length} / {filtered.length}
            </span>
            <div className='flex gap-2 items-center'>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={!current}
                onClick={() => changePage(current - 1)}
              >
                {common('previousPage')}
              </Button>
              <span className='text-xs tabular-nums'>
                {current + 1} / {last + 1}
              </span>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={current === last}
                onClick={() => changePage(current + 1)}
              >
                {common('nextPage')}
              </Button>
            </div>
          </>
        )
      }
    >
      {rows.length === 0 ? (
        <div className='p-4'>
          <EmptyInline
            message={
              term
                ? t('viewDialog.noSearchResult')
                : risk
                  ? t('intel.pendingMembers')
                  : t('viewDialog.empty')
            }
          />
        </div>
      ) : (
        <Table className='text-xs tabular-nums'>
          <TableHeader>
            <TableRow>
              {onRemove && (
                <TableHead className='w-8'>
                  <Checkbox
                    aria-label={t('intel.selectPage')}
                    checked={
                      checked.length === rows.length
                        ? true
                        : checked.length
                          ? 'indeterminate'
                          : false
                    }
                    onCheckedChange={(v) => setSelected(v ? rows : [])}
                  />
                </TableHead>
              )}
              <TableHead>{t('dialog.ipList')}</TableHead>
              {risk && (
                <>
                  <TableHead>{profile('score')}</TableHead>
                  <TableHead>{profile('confidence')}</TableHead>
                </>
              )}
              {auto ? (
                <TableHead>
                  {risk ? t('intel.assessed') : t('viewDialog.capturedAt')}
                </TableHead>
              ) : (
                <TableHead>{t('columns.type')}</TableHead>
              )}
              {!risk && (
                <TableHead>
                  {auto ? t('intel.remaining') : t('intel.coverage')}
                </TableHead>
              )}
              {onRemove && (
                <TableHead className='text-center'>
                  {t('columns.actions')}
                </TableHead>
              )}
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((ip) => {
              const entry = meta.get(ip);
              const [addr, mask] = ip.split('/');
              const bits = addressBits(addr);
              return (
                <TableRow key={ip}>
                  {onRemove && (
                    <TableCell>
                      <Checkbox
                        checked={checked.includes(ip)}
                        aria-label={ip}
                        onCheckedChange={(v) =>
                          setSelected(
                            v
                              ? [...checked, ip]
                              : checked.filter((value) => value !== ip),
                          )
                        }
                      />
                    </TableCell>
                  )}
                  <TableCell className='font-mono'>
                    {group && bits ? (
                      <Link
                        className='text-primary hover:underline'
                        href={
                          '/ip-profiles?' +
                          new URLSearchParams({ remote_addr: ip })
                        }
                        title={profile('open', { ip })}
                      >
                        {ip}
                      </Link>
                    ) : (
                      ip
                    )}
                  </TableCell>
                  {risk && (
                    <>
                      <TableCell>{entry?.score ?? '—'}</TableCell>
                      <TableCell>
                        {entry?.confidence === undefined
                          ? '—'
                          : fmt.number(entry.confidence, {
                              style: 'percent',
                              maximumFractionDigits: 1,
                            })}
                      </TableCell>
                    </>
                  )}
                  <TableCell>
                    {auto
                      ? entry?.captured_at
                        ? formatDateTime(entry.captured_at)
                        : '—'
                      : (bits === 32 ? 'IPv4' : bits === 128 ? 'IPv6' : '—') +
                        (mask ? ' CIDR' : '')}
                  </TableCell>
                  {!risk && (
                    <TableCell>
                      {auto
                        ? entry
                          ? formatIPGroupBanRemaining(
                              entry.captured_at,
                              ttl,
                              undefined,
                              (key, values) => t(key, values),
                            )
                          : '—'
                        : !mask
                          ? '1'
                          : bits === 32
                            ? fmt.number(2 ** (32 - Number(mask)))
                            : '—'}
                    </TableCell>
                  )}
                  {onRemove && (
                    <TableCell>
                      <ListActions>
                        <ListActionButton
                          type='button'
                          icon={Trash2}
                          tone='destructive'
                          label={t('viewDialog.deleteIp', { ip })}
                          onClick={() => remove([ip])}
                        />
                      </ListActions>
                    </TableCell>
                  )}
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}
    </DataTableFrame>
  );
}
