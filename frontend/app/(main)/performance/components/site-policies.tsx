'use client';

import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronLeft,
  ChevronRight,
  Copy,
  Gauge,
  Globe,
  Pencil,
  Trash2,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { toast } from 'sonner';
import {
  ConfirmDialog,
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  SearchInput,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  SitePerformanceService,
  sitePerformanceQueryKey,
  type PerformancePolicy,
  type SitePerformancePolicies,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

type Action = { type: 'assign' | 'delete'; policy: PerformancePolicy };

export function SitePolicies() {
  const t = useTranslations('performancePolicies');
  const client = useQueryClient();
  const query = useQuery({
    queryKey: sitePerformanceQueryKey,
    queryFn: () => SitePerformanceService.list(),
  });
  const [action, setAction] = useState<Action>();
  const [saving, setSaving] = useState(false);
  async function apply(run: () => Promise<void>, message: string) {
    setSaving(true);
    try {
      await run();
      toast.success(message);
      setAction(undefined);
      await client.invalidateQueries({ queryKey: sitePerformanceQueryKey });
    } catch (error) {
      toast.error(getErrorMessage(error, t('operationFailed')));
    } finally {
      setSaving(false);
    }
  }
  if (query.isPending) return <Skeleton className='h-28 w-full' />;
  if (query.isError)
    return (
      <ErrorInline
        message={getErrorMessage(query.error, t('loadFailed'))}
        onRetry={() => void query.refetch()}
      />
    );
  const { policies, sites } = query.data;
  if (!policies.length)
    return <EmptyStateWithBorder icon={Gauge} description={t('noPolicies')} />;
  const counts = new Map<number, number>();
  for (const site of sites)
    counts.set(site.policy_id, (counts.get(site.policy_id) ?? 0) + 1);
  const close = () => {
    if (!saving) setAction(undefined);
  };
  return (
    <>
      <DataTableFrame>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('name')}</TableHead>
              <TableHead>{t('overrides')}</TableHead>
              <TableHead>{t('sites')}</TableHead>
              <TableHead className='text-center'>{t('actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {policies.map((policy) => {
              const edit = '/performance/editor?scope=site&id=' + policy.id;
              const overrides = Object.keys(policy.settings)
                .filter((key) => key !== 'rules')
                .map((key) => t('fields.' + key + '.label'));
              if (policy.settings.rules?.length)
                overrides.push(
                  t('conditions.count', {
                    count: policy.settings.rules.length,
                  }),
                );
              return (
                <TableRow key={policy.id}>
                  <TableCell className='max-w-60 whitespace-normal break-all font-medium'>
                    {policy.name}
                  </TableCell>
                  <TableCell className='max-w-md whitespace-normal text-muted-foreground'>
                    {overrides.length ? overrides.join(' · ') : t('inherit')}
                  </TableCell>
                  <TableCell className='tabular-nums'>
                    {counts.get(policy.id) ?? 0}
                  </TableCell>
                  <TableCell>
                    <ListActions align='center'>
                      <ListActionButton
                        icon={Globe}
                        label={t('assignSites')}
                        data-testid={'assign-sites-' + policy.id}
                        onClick={() => setAction({ type: 'assign', policy })}
                      />
                      <ListActionButton
                        icon={Pencil}
                        label={t('edit')}
                        href={edit}
                      />
                      <ListActionButton
                        icon={Copy}
                        label={t('copy')}
                        href={edit + '&copy=1'}
                      />
                      <ListActionButton
                        icon={Trash2}
                        tone='destructive'
                        label={t('delete')}
                        onClick={() => setAction({ type: 'delete', policy })}
                      />
                    </ListActions>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      </DataTableFrame>
      {action?.type === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && close()}
          loading={saving}
          title={t('deleteTitle', { name: action.policy.name })}
          description={t('deleteSites', {
            count: counts.get(action.policy.id) ?? 0,
          })}
          confirmLabel={t('delete')}
          cancelLabel={t('cancel')}
          onConfirm={() =>
            apply(
              () => SitePerformanceService.remove(action.policy.id),
              t('deleted'),
            )
          }
        />
      )}
      {action?.type === 'assign' && (
        <Assignment
          policy={action.policy}
          data={query.data}
          saving={saving}
          close={close}
          save={(id, ids) =>
            apply(() => SitePerformanceService.assign(id, ids), t('siteSaved'))
          }
        />
      )}
    </>
  );
}

const pageSize = 100;

function Assignment({
  policy,
  data,
  saving,
  close,
  save,
}: {
  policy: PerformancePolicy;
  data: SitePerformancePolicies;
  saving: boolean;
  close: () => void;
  save: (id: number, ids: number[]) => Promise<void>;
}) {
  const t = useTranslations('performancePolicies');
  const tc = useTranslations('common');
  const [clear, setClear] = useState(false);
  const [page, setPage] = useState(0);
  const [search, setSearch] = useState('');
  const [selected, setSelected] = useState(new Set<number>());
  const names = new Map(data.policies.map((p) => [p.id, p.name]));
  const keyword = search.trim().toLowerCase();
  const targets = data.sites.filter(
    (site) => (site.policy_id === policy.id) === clear,
  );
  const visible = targets.filter(
    (site) =>
      site.site_name.toLowerCase().includes(keyword) ||
      String(site.id).includes(keyword),
  );
  const pages = Math.ceil(visible.length / pageSize);
  const current = Math.min(page, Math.max(0, pages - 1));
  const start = current * pageSize;
  const checked = visible.filter((site) => selected.has(site.id)).length;
  function toggle(ids: number[], checked: boolean) {
    const next = new Set(selected);
    for (const id of ids) {
      if (checked) next.add(id);
      else next.delete(id);
    }
    setSelected(next);
  }
  return (
    <Dialog open onOpenChange={(open) => !open && close()}>
      <DialogContent className='flex max-h-[85dvh] flex-col sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle className='break-all'>{policy.name}</DialogTitle>
          <DialogDescription>
            {clear ? t('clearHint') : t('assignHint')}
          </DialogDescription>
        </DialogHeader>
        <Tabs
          value={clear ? 'clear' : 'assign'}
          onValueChange={(value) => {
            setClear(value === 'clear');
            setSelected(new Set());
            setSearch('');
            setPage(0);
          }}
        >
          <TabsList variant='line'>
            <TabsTrigger value='assign' disabled={saving}>
              {t('assignSites')}
            </TabsTrigger>
            <TabsTrigger
              value='clear'
              disabled={saving}
              data-testid='clear-sites'
            >
              {t('assignedSites')}
            </TabsTrigger>
          </TabsList>
        </Tabs>
        <SearchInput
          containerClassName='sm:w-full'
          aria-label={t('searchSites')}
          placeholder={t('searchSites')}
          value={search}
          onValueChange={(v) => {
            setSearch(v);
            setPage(0);
          }}
          disabled={saving}
        />
        {visible.length > 0 && (
          <label className='flex items-center gap-2 text-sm'>
            <Checkbox
              data-testid='select-sites'
              disabled={saving}
              checked={
                checked > 0 && checked < visible.length
                  ? 'indeterminate'
                  : checked === visible.length
              }
              onCheckedChange={(v) =>
                toggle(
                  visible.map((s) => s.id),
                  v === true,
                )
              }
            />
            {t('selectAll')} ({visible.length})
          </label>
        )}
        <div
          key={current}
          className='min-h-0 overflow-y-auto divide-y divide-dashed'
        >
          {!visible.length && (
            <p className='py-6 text-center text-sm text-muted-foreground'>
              {targets.length ? t('noMatch') : t('noSites')}
            </p>
          )}
          {visible.slice(start, start + pageSize).map((site) => (
            <label
              key={site.id}
              className='flex items-center gap-2 py-2 text-sm'
            >
              <Checkbox
                data-testid={'site-' + site.id}
                disabled={saving}
                checked={selected.has(site.id)}
                onCheckedChange={(v) => toggle([site.id], v === true)}
              />
              <span className='break-all'>
                {site.site_name}{' '}
                <span className='text-xs text-muted-foreground tabular-nums'>
                  #{site.id}
                </span>
              </span>
              <span className='ml-auto max-w-40 break-all text-xs text-muted-foreground'>
                {names.get(site.policy_id) ?? t('inherit')}
              </span>
            </label>
          ))}
        </div>
        {pages > 1 && (
          <ListActions align='end'>
            <ListActionButton
              icon={ChevronLeft}
              label={tc('previousPage')}
              disabled={!current}
              onClick={() => setPage(current - 1)}
            />
            <span className='px-2 text-xs tabular-nums'>
              {current + 1} / {pages}
            </span>
            <ListActionButton
              icon={ChevronRight}
              label={tc('nextPage')}
              disabled={current + 1 === pages}
              onClick={() => setPage(current + 1)}
            />
          </ListActions>
        )}
        {selected.size > 10000 && (
          <p role='alert' className='text-sm text-destructive'>
            {t('batchLimit')}
          </p>
        )}
        <DialogFooter>
          <Button variant='outline' disabled={saving} onClick={close}>
            {t('cancel')}
          </Button>
          <Button
            data-testid='save-sites'
            disabled={saving || !selected.size || selected.size > 10000}
            onClick={() => void save(clear ? 0 : policy.id, [...selected])}
          >
            {clear
              ? t('clearCount', { count: selected.size })
              : t('applyCount', { count: selected.size })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
