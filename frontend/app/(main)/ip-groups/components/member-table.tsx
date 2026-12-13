'use client';

import { useMemo, useState } from 'react';
import Link from 'next/link';
import { ArrowDown, ArrowUp, ArrowUpDown, Trash2 } from 'lucide-react';
import { useFormatter, useLocale, useTranslations } from 'next-intl';
import {
  DataTableFrame,
  ListActionButton,
  ListActions,
  EmptyInline,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { useTableEnd } from '@/hooks/use-table-end';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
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

type Sort = { key: 'captured' | 'remaining'; desc: boolean };
const unknown = 'unknown';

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
  const detail = !!group && !preview;
  const pageSize = detail ? 50 : 10;
  const [country, setCountry] = useState('');
  const [sort, setSort] = useState<Sort>();
  const locale = useLocale();
  const labels = useMemo(
    () => new Intl.DisplayNames([locale], { type: 'region' }),
    [locale],
  );
  const countries = group?.member_countries;
  const options = useMemo(
    () =>
      !detail || !countries
        ? []
        : [...new Set(ips.map((ip) => countries[ip] || unknown))].sort(),
    [ips, detail, countries],
  );
  const selectedCountry = options.includes(country) ? country : '';
  const meta = useMemo(
    () => new Map(group?.ext_ips?.map((e) => [e.ip, e])),
    [group?.ext_ips],
  );
  const term = search.trim().toLowerCase();
  const filtered = useMemo(() => {
    const items =
      !term && !selectedCountry
        ? ips
        : ips.filter(
            (ip) =>
              (!term || ip.toLowerCase().includes(term)) &&
              (!selectedCountry ||
                (countries?.[ip] || unknown) === selectedCountry),
          );
    if (!sort) return items;
    const rank = (ip: string) => {
      const entry = meta.get(ip);
      if (!entry) return null;
      if (sort.key === 'remaining' && ttl <= 0) return Infinity;
      const time = Date.parse(entry.captured_at);
      return Number.isFinite(time) ? time : null;
    };
    // A fixed group TTL preserves capture order. Permanent entries tie; unknowns are always last.
    return items
      .map((ip) => ({ ip, value: rank(ip) }))
      .sort((a, b) =>
        a.value === b.value
          ? 0
          : a.value === null
            ? 1
            : b.value === null
              ? -1
              : (a.value < b.value ? -1 : 1) * (sort.desc ? -1 : 1),
      )
      .map((item) => item.ip);
  }, [ips, term, countries, selectedCountry, sort, meta, ttl]);
  const last = Math.max(0, Math.ceil(filtered.length / pageSize) - 1);
  const current = Math.min(page, last);
  const start = detail ? 0 : current * pageSize;
  const rows = filtered.slice(start, preview ? 5 : (current + 1) * pageSize);
  const more = detail && current < last;
  const load = () => setPage(current + 1);
  const { scroll, sentinel } = useTableEnd(more, load);
  const selectedSet = new Set(selected);
  const checked = rows.filter((ip) => selectedSet.has(ip));
  const countryLabel = (code: string) =>
    code === unknown ? t('intel.unknownCountry') : (labels.of(code) ?? code);
  const sortHead = (key: Sort['key'], label: string) => {
    if (!detail) return <TableHead>{label}</TableHead>;
    const active = sort?.key === key;
    const Icon = active ? (sort.desc ? ArrowDown : ArrowUp) : ArrowUpDown;
    return (
      <TableHead
        aria-sort={active ? (sort.desc ? 'descending' : 'ascending') : 'none'}
      >
        <button
          type='button'
          className='inline-flex items-center gap-1 hover:text-foreground'
          onClick={() => {
            setSort({ key, desc: active ? !sort.desc : true });
            changePage(0);
            scroll.current?.scrollTo?.({ top: 0 });
          }}
        >
          {label}
          <Icon className='size-3.5' aria-hidden='true' />
        </button>
      </TableHead>
    );
  };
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
          {detail && (
            <Select
              value={selectedCountry || 'all'}
              disabled={!countries}
              onValueChange={(value) => {
                setCountry(value === 'all' ? '' : value);
                changePage(0);
                scroll.current?.scrollTo?.({ top: 0 });
              }}
            >
              <SelectTrigger size='sm' aria-label={t('intel.country')}>
                <SelectValue placeholder={t('intel.allCountries')} />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>
                  {countries
                    ? t('intel.allCountries')
                    : t('intel.countryUnavailable')}
                </SelectItem>
                {options.map((code) => (
                  <SelectItem key={code} value={code}>
                    {countryLabel(code)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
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
                scroll.current?.scrollTo?.({ top: 0 });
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
        detail ? (
          <>
            <span className='text-xs text-muted-foreground tabular-nums'>
              {rows.length} / {filtered.length}
            </span>
            {more && typeof IntersectionObserver === 'undefined' && (
              <Button type='button' size='sm' variant='outline' onClick={load}>
                {common('nextPage')}
              </Button>
            )}
          </>
        ) : (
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
        )
      }
    >
      {rows.length === 0 ? (
        <div className='p-4'>
          <EmptyInline
            message={
              term || selectedCountry
                ? t('viewDialog.noSearchResult')
                : risk
                  ? t('intel.pendingMembers')
                  : t('viewDialog.empty')
            }
          />
        </div>
      ) : (
        <Table
          className='text-xs tabular-nums'
          containerProps={
            detail
              ? {
                  ref: scroll,
                  tabIndex: 0,
                  role: 'region',
                  'aria-label': t('intel.members', { count: filtered.length }),
                  className:
                    'max-h-[min(64dvh,48rem)] overflow-auto overscroll-contain',
                }
              : undefined
          }
        >
          <TableHeader
            className={detail ? 'sticky top-0 z-10 bg-background' : undefined}
          >
            <TableRow>
              {onRemove && (
                <TableHead className='w-8'>
                  <Checkbox
                    aria-label={t(
                      detail ? 'intel.selectLoaded' : 'intel.selectPage',
                    )}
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
              {detail && <TableHead>{t('intel.country')}</TableHead>}
              {risk && (
                <>
                  <TableHead>{profile('score')}</TableHead>
                  <TableHead>{profile('confidence')}</TableHead>
                </>
              )}
              {auto ? (
                sortHead(
                  'captured',
                  risk ? t('intel.assessed') : t('viewDialog.capturedAt'),
                )
              ) : (
                <TableHead>{t('columns.type')}</TableHead>
              )}
              {!risk &&
                (auto ? (
                  sortHead('remaining', t('intel.remaining'))
                ) : (
                  <TableHead>{t('intel.coverage')}</TableHead>
                ))}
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
                        checked={selectedSet.has(ip)}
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
                  {detail && (
                    <TableCell>
                      {countries ? countryLabel(countries[ip] || unknown) : '—'}
                    </TableCell>
                  )}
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
            {more && (
              <TableRow ref={sentinel} aria-hidden='true'>
                <TableCell colSpan={12} className='h-px p-0' />
              </TableRow>
            )}
          </TableBody>
        </Table>
      )}
    </DataTableFrame>
  );
}
