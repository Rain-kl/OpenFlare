'use client';

import { Suspense, useState } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useMutation } from '@tanstack/react-query';
import { ArrowLeft, Download, RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { RequireAdminAuth } from '@/components/auth/require-auth';
import {
  PageContainer,
  PageHeader,
  SectionCard,
  ConfirmDialog,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { WafService, type WAFIPGroup } from '@/lib/services/openflare';
import { formatDateTime, getErrorMessage } from '@/lib/utils';
import { buildIPGroupPayloadFromGroup } from '@/lib/utils/ip-group';
import { GroupSettings, GroupStatus } from '../components/group-settings';
import {
  useGroup,
  useInvalidateGroups,
  useSaveGroup,
} from '../components/group-actions';
import { MemberTable } from '../components/member-table';
import { IPGroupDialog } from '../components/ip-group-dialog';
import { IPGroupTestDialog } from '../components/ip-group-test-dialog';

function exportMembers(group: WAFIPGroup) {
  const blob = new Blob([group.ip_list.join('\n') + '\n'], {
    type: 'text/plain',
  });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = 'ip-group-' + group.id + '.txt';
  anchor.click();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

function Detail({
  group,
  refresh,
  fetching,
}: {
  group: WAFIPGroup;
  refresh: () => void;
  fetching: boolean;
}) {
  const t = useTranslations('ipGroups');
  const router = useRouter();
  const [editing, setEditing] = useState(false);
  const [testOpen, setTestOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [remove, setRemove] = useState<string[]>([]);
  const invalidate = useInvalidateGroups();
  const save = useSaveGroup();
  const onError = (err: unknown) =>
    toast.error(getErrorMessage(err, t('operationFailed')));
  const sync = useMutation({
    mutationFn: () => WafService.syncIPGroup(group.id),
    onSuccess: () => toast.success(t('synced')),
    onError,
    onSettled: () => invalidate(),
  });
  const drop = useMutation({
    mutationFn: () => WafService.deleteIPGroup(group.id),
    onSuccess: () => {
      toast.success(t('deleted'));
      router.replace('/ip-groups');
      void invalidate();
    },
    onError,
  });
  const test = useMutation({
    mutationFn: () =>
      WafService.testIPGroup({ auto_config: group.auto_config }),
    onSuccess: () => setTestOpen(true),
    onError,
  });
  const risk = group.builtin_key === 'high_risk';
  const custom = !group.builtin_key;
  const busy = save.isPending || sync.isPending || drop.isPending;
  return (
    <>
      <PageHeader title={group.name} badge={<GroupStatus group={group} />} />
      <SectionCard
        title={t('viewDialog.summary', {
          type: t(`types.${group.type}`),
          count: group.ip_list.length,
        })}
        description={t('intel.references', {
          count: group.referenced_by_rule_count,
        })}
        contentClassName='space-y-3'
      >
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            size='sm'
            variant='outline'
            disabled={fetching || busy}
            onClick={refresh}
          >
            <RefreshCw />
            {t('refresh')}
          </Button>
          <Button
            size='sm'
            variant='outline'
            disabled={!group.ip_list.length}
            onClick={() => exportMembers(group)}
          >
            <Download />
            {t('intel.export')}
          </Button>
          {custom && group.type === 'automatic' && (
            <Button
              size='sm'
              variant='outline'
              onClick={() => test.mutate()}
              disabled={busy || test.isPending}
            >
              {t('actions.test')}
            </Button>
          )}
          {custom && (
            <>
              <Button
                size='sm'
                variant='outline'
                disabled={busy}
                onClick={() => setEditing(true)}
              >
                {t('actions.edit')}
              </Button>
              <Button
                size='sm'
                variant='outline'
                disabled={busy || group.referenced_by_rule_count > 0}
                onClick={() => setDeleting(true)}
              >
                {t('actions.delete')}
              </Button>
            </>
          )}
          {group.type !== 'manual' && !risk && (
            <Button
              size='sm'
              disabled={busy || !group.enabled}
              onClick={() => sync.mutate()}
            >
              {group.type === 'automatic'
                ? t('actions.runNow')
                : t('actions.syncNow')}
            </Button>
          )}
        </div>
        <div className='flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground tabular-nums'>
          {group.last_synced_at && group.last_sync_status && (
            <span>
              {t('intel.last')}: {formatDateTime(group.last_synced_at)}
            </span>
          )}
          {group.next_sync_at && (
            <span>
              {t('intel.next')}: {formatDateTime(group.next_sync_at)}
            </span>
          )}
          <span>
            {t('columns.updatedAt')}: {formatDateTime(group.updated_at)}
          </span>
        </div>
      </SectionCard>
      <div className='grid min-w-0 gap-6 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]'>
        <MemberTable
          group={group}
          ips={group.ip_list}
          onRemove={custom && !busy ? setRemove : undefined}
        />
        <GroupSettings group={group} save={save} />
      </div>
      <IPGroupDialog
        open={editing}
        group={group}
        onOpenChange={setEditing}
        submitting={save.isPending}
        onSubmit={async (payload) => {
          await save.mutateAsync({ id: group.id, payload });
        }}
      />
      <IPGroupTestDialog
        open={testOpen}
        loading={test.isPending}
        result={test.data ?? null}
        onOpenChange={setTestOpen}
      />
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: group.name })}
        loading={drop.isPending}
        onConfirm={() => drop.mutate()}
      />
      <ConfirmDialog
        open={!!remove.length}
        onOpenChange={(open) => {
          if (!open) setRemove([]);
        }}
        title={t('viewDialog.deleteTitle')}
        description={t('intel.confirmRemove', {
          count: remove.length,
          name: group.name,
        })}
        loading={save.isPending}
        onConfirm={() => {
          const items = group.ip_list.filter((ip) => !remove.includes(ip));
          save.mutate(
            {
              id: group.id,
              payload: buildIPGroupPayloadFromGroup(group, items),
            },
            { onSuccess: () => setRemove([]) },
          );
        }}
      />
    </>
  );
}

function FromQuery() {
  const t = useTranslations('ipGroups');
  const id = Number(useSearchParams().get('id'));
  const group = useGroup(id);
  return (
    <PageContainer>
      <Button variant='link' size='sm' className='w-fit px-0' asChild>
        <Link href='/ip-groups'>
          <ArrowLeft />
          {t('intel.back')}
        </Link>
      </Button>
      {group.isLoading ? (
        <LoadingStateWithBorder description={t('loading')} />
      ) : group.isError ? (
        <ErrorInline
          message={getErrorMessage(group.error, t('operationFailed'))}
          onRetry={() => group.refetch()}
        />
      ) : group.data ? (
        <Detail
          key={id}
          group={group.data}
          fetching={group.isFetching}
          refresh={() => group.refetch()}
        />
      ) : (
        <ErrorInline message={t('viewDialog.noGroup')} />
      )}
    </PageContainer>
  );
}

export default function GroupDetailPage() {
  return (
    <RequireAdminAuth>
      <Suspense fallback={<LoadingStateWithBorder />}>
        <FromQuery />
      </Suspense>
    </RequireAdminAuth>
  );
}
