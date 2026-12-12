'use client';

import { useQuery } from '@tanstack/react-query';
import { ArrowUpRight, Network, Plus, RefreshCw } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { RequireAdminAuth } from '@/components/auth/require-auth';
import {
  PageContainer,
  PageHeader,
  LoadingStateWithBorder,
  ErrorInline,
  EmptyStateWithBorder,
  EmptyInline,
  DataTableFrame,
  ListActions,
  ListActionButton,
  ListActionSwitch,
  SearchInput,
  SectionCard,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { WafService, type WAFIPGroup } from '@/lib/services/openflare';
import { getErrorMessage, formatDateTime } from '@/lib/utils';
import { buildIPGroupPayloadFromGroup } from '@/lib/utils/ip-group';
import { groupKey, useSaveGroup } from './components/group-actions';
import { GroupSettings, GroupStatus } from './components/group-settings';
import { MemberTable } from './components/member-table';
import { IPGroupDialog } from './components/ip-group-dialog';

const detailHref = (group: WAFIPGroup) => '/ip-groups/detail?id=' + group.id;

function GroupList({ groups }: { groups: WAFIPGroup[] }) {
  const t = useTranslations('ipGroups');
  const profile = useTranslations('ipProfiles');
  const [selected, setSelected] = useState<number>();
  const [search, setSearch] = useState('');
  const [type, setType] = useState('all');
  const [status, setStatus] = useState('all');
  const save = useSaveGroup();
  const term = search.trim().toLowerCase();
  const matches = groups
    .filter(
      (g) =>
        (type === 'all' || g.type === type) &&
        (status === 'all' ||
          (status === 'failed'
            ? g.last_sync_status === 'failed'
            : g.enabled === (status === 'enabled'))) &&
        (!term ||
          g.name.toLowerCase().includes(term) ||
          g.ip_list.some((ip) => ip.toLowerCase().includes(term))),
    )
    .sort(
      (a, b) =>
        Number(b.builtin_key === 'high_risk') -
        Number(a.builtin_key === 'high_risk'),
    );
  const current = matches.find((g) => g.id === selected) ?? matches[0];
  return (
    <>
      <DataTableFrame
        className='@container'
        frameClassName='[&>[data-slot=table-container]]:max-h-[26rem]'
        toolbar={
          <div className='flex w-full flex-wrap items-center gap-2'>
            <h2 className='mr-auto text-sm font-semibold'>
              {t('listTitle')} ({matches.length})
            </h2>
            <SearchInput
              aria-label={t('intel.search')}
              placeholder={t('intel.search')}
              value={search}
              onValueChange={setSearch}
            />
            <Select value={type} onValueChange={setType}>
              <SelectTrigger aria-label={t('columns.type')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('intel.allTypes')}</SelectItem>
                {(['manual', 'automatic', 'subscription'] as const).map((k) => (
                  <SelectItem key={k} value={k}>
                    {t(`types.${k}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={status} onValueChange={setStatus}>
              <SelectTrigger aria-label={t('columns.status')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('intel.allStates')}</SelectItem>
                <SelectItem value='enabled'>{t('enabled')}</SelectItem>
                <SelectItem value='disabled'>{t('disabled')}</SelectItem>
                <SelectItem value='failed'>{t('intel.failed')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        }
      >
        {!current ? (
          <div className='p-4'>
            <EmptyInline message={t('intel.noMatch')} />
          </div>
        ) : (
          <Table className='text-xs tabular-nums'>
            <TableHeader className='sticky top-0 z-10 bg-background'>
              <TableRow>
                <TableHead>{t('columns.name')}</TableHead>
                <TableHead className='hidden @xl:table-cell'>
                  {t('columns.type')}
                </TableHead>
                <TableHead className='hidden @xl:table-cell'>
                  {t('columns.ipCount')}
                </TableHead>
                <TableHead>
                  <span className='@xl:hidden'>{t('columns.status')}</span>
                  <span className='hidden @xl:inline'>
                    {t('columns.syncStatus')}
                  </span>
                </TableHead>
                <TableHead className='hidden @4xl:table-cell'>
                  {t('columns.refCount')}
                </TableHead>
                <TableHead className='hidden @4xl:table-cell'>
                  {t('columns.updatedAt')}
                </TableHead>
                <TableHead className='text-center @max-xl:px-1'>
                  {t('columns.actions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {matches.map((group) => (
                <TableRow
                  key={group.id}
                  data-state={current.id === group.id ? 'selected' : undefined}
                  className='cursor-pointer'
                  onClick={() => setSelected(group.id)}
                >
                  <TableCell className='@max-5xl:w-full @max-5xl:max-w-0'>
                    <label className='flex items-center gap-2 cursor-pointer'>
                      <input
                        type='radio'
                        name='preview'
                        aria-label={group.name}
                        className='accent-primary'
                        checked={current.id === group.id}
                        onChange={() => setSelected(group.id)}
                      />
                      <span className='min-w-0'>
                        <span
                          className='block max-w-64 truncate font-medium'
                          title={group.name}
                        >
                          {group.name}
                        </span>
                        <span className='block truncate text-muted-foreground'>
                          {group.builtin_key
                            ? t('intel.builtin')
                            : t('intel.custom')}{' '}
                          · #{group.id}
                        </span>
                      </span>
                    </label>
                  </TableCell>
                  <TableCell className='hidden @xl:table-cell'>
                    {t(`types.${group.type}`)}
                  </TableCell>
                  <TableCell className='hidden @xl:table-cell'>
                    {group.ip_list.length}
                  </TableCell>
                  <TableCell className='@max-xl:px-1 @max-xl:*:whitespace-normal @max-xl:*:break-keep @max-xl:*:text-center'>
                    <GroupStatus group={group} />
                  </TableCell>
                  <TableCell className='hidden @4xl:table-cell'>
                    {group.referenced_by_rule_count}
                  </TableCell>
                  <TableCell className='hidden @4xl:table-cell'>
                    {formatDateTime(group.updated_at)}
                  </TableCell>
                  <TableCell>
                    <ListActions stopPropagation>
                      <ListActionSwitch
                        checked={group.enabled}
                        disabled={save.isPending}
                        ariaLabel={t('intel.toggle', { name: group.name })}
                        onCheckedChange={(enabled) =>
                          save.mutate({
                            id: group.id,
                            payload: {
                              ...buildIPGroupPayloadFromGroup(group),
                              enabled,
                            },
                          })
                        }
                      />
                      <ListActionButton
                        icon={ArrowUpRight}
                        label={t('viewDialog.titleNamed', { name: group.name })}
                        href={detailHref(group)}
                      />
                    </ListActions>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </DataTableFrame>
      {current && (
        <SectionCard
          key={current.id}
          title={<span className='break-all'>{current.name}</span>}
          description={t(`types.${current.type}`)}
          action={
            <div className='flex flex-col gap-1 sm:flex-row'>
              <Button size='sm' variant='outline' asChild>
                <Link href={detailHref(current)}>{t('actions.view')}</Link>
              </Button>
              <Button size='sm' variant='outline' asChild>
                <Link href='/ip-profiles'>{profile('title')}</Link>
              </Button>
            </div>
          }
          contentClassName='grid min-w-0 gap-5 lg:grid-cols-[2fr_3fr]'
        >
          <GroupSettings group={current} save={save} />
          <MemberTable ips={current.ip_list} group={current} preview />
        </SectionCard>
      )}
    </>
  );
}

function Groups() {
  const t = useTranslations('ipGroups');
  const query = useQuery({
    queryKey: groupKey,
    queryFn: () => WafService.listIPGroups(),
  });
  const [creating, setCreating] = useState(false);
  const save = useSaveGroup();
  return (
    <PageContainer>
      <PageHeader
        icon={Network}
        title={t('title')}
        description={t('intel.subtitle')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => query.refetch()}
              disabled={query.isFetching}
            >
              <RefreshCw className='size-3.5' />
              {t('refresh')}
            </Button>
            <Button size='sm' onClick={() => setCreating(true)}>
              <Plus className='size-3.5' />
              {t('create')}
            </Button>
          </>
        }
      />
      {query.isLoading ? (
        <LoadingStateWithBorder description={t('loading')} />
      ) : query.isError ? (
        <ErrorInline
          message={getErrorMessage(query.error, t('operationFailed'))}
          onRetry={() => query.refetch()}
        />
      ) : query.data?.length ? (
        <GroupList groups={query.data} />
      ) : (
        <EmptyStateWithBorder icon={Network} description={t('empty')} />
      )}
      <IPGroupDialog
        open={creating}
        group={null}
        onOpenChange={setCreating}
        submitting={save.isPending}
        onSubmit={async (payload) => {
          await save.mutateAsync({ payload });
        }}
      />
    </PageContainer>
  );
}
export default function IPGroupsPage() {
  return (
    <RequireAdminAuth>
      <Groups />
    </RequireAdminAuth>
  );
}
