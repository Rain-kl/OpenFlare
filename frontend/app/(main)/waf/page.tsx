'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Loader2, Plus, RefreshCw, Shield } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useRouter } from 'next/navigation';
import { useState } from 'react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import type { WAFRule } from '@/lib/services/openflare';
import { WafService } from '@/lib/services/openflare';
import { ruleGroupSitesQueryKey } from '@/lib/services/openflare/waf.service';

import { CreateRuleDialog } from './components/create-rule-dialog';
import { getErrorMessage } from './components/helpers';
import { RuleGroupsTable } from './components/rule-groups-table';

const ruleGroupsQueryKey = ['openflare', 'waf', 'rule-groups'];

export default function WafPage() {
  const t = useTranslations('waf');
  const tCommon = useTranslations('common');
  const router = useRouter();
  const queryClient = useQueryClient();
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<WAFRule | null>(null);

  const groupsQuery = useQuery({
    queryKey: ruleGroupsQueryKey,
    queryFn: () => WafService.listRuleGroups(),
  });

  const invalidate = async () => {
    await queryClient.invalidateQueries({ queryKey: ruleGroupsQueryKey });
  };

  const createMutation = useMutation({
    mutationFn: (name: string) => WafService.createRule({ name }),
    onSuccess: (rule) => {
      toast.success(t('created'));
      setCreateOpen(false);
      router.push(`/waf/rules/editor?id=${rule.id}`);
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('operationFailed')));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: number) => WafService.deleteRuleGroup(id),
    onSuccess: async () => {
      toast.success(t('groupDeleted'));
      setDeleteTarget(null);
      await invalidate();
    },
    onError: (error) => {
      toast.error(getErrorMessage(error, t('operationFailed')));
    },
  });

  const handleRefresh = () => {
    void invalidate();
    void queryClient.invalidateQueries({ queryKey: ruleGroupSitesQueryKey });
  };

  const groups = groupsQuery.data ?? [];
  const loading = groupsQuery.isLoading;
  const error = groupsQuery.error ?? null;

  return (
    <PageContainer>
      <PageHeader
        icon={Shield}
        title={t('title')}
        actions={
          <Button
            variant='secondary'
            size='sm'
            onClick={() => setCreateOpen(true)}
          >
            <Plus data-icon='inline-start' />
            {t('createRule')}
          </Button>
        }
      />

      <Card className='border-dashed shadow-none'>
        <CardHeader className='pb-3'>
          <div className='flex items-center justify-between gap-3'>
            <div>
              <CardTitle className='text-base font-semibold'>
                {t('ruleGroups')}
              </CardTitle>
              <CardDescription>{t('ruleGroupsDesc')}</CardDescription>
            </div>
            <Button
              variant='outline'
              size='sm'
              className='h-7 text-xs'
              onClick={handleRefresh}
              disabled={groupsQuery.isFetching}
            >
              {groupsQuery.isFetching ? (
                <Loader2 className='size-3.5 mr-1 animate-spin' />
              ) : (
                <RefreshCw className='size-3.5 mr-1' />
              )}
              {t('refresh')}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loading ? (
            <LoadingStateWithBorder icon={Shield} description={t('loading')} />
          ) : error ? (
            <div className='p-8 border border-dashed rounded-lg'>
              <ErrorInline
                message={getErrorMessage(error, t('operationFailed'))}
                onRetry={handleRefresh}
                className='justify-center'
              />
            </div>
          ) : groups.length === 0 ? (
            <EmptyStateWithBorder icon={Shield} description={t('empty')} />
          ) : (
            <RuleGroupsTable
              groups={groups}
              onEdit={(rule) => router.push(`/waf/rules/editor?id=${rule.id}`)}
              onDelete={setDeleteTarget}
            />
          )}
        </CardContent>
      </Card>

      <CreateRuleDialog
        open={createOpen}
        pending={createMutation.isPending}
        onOpenChange={setCreateOpen}
        onCreate={async (name) => {
          await createMutation.mutateAsync(name);
        }}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: deleteTarget?.name ?? '' })}
        confirmLabel={
          deleteMutation.isPending ? t('deleting') : t('confirmDelete')
        }
        cancelLabel={tCommon('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </PageContainer>
  );
}
