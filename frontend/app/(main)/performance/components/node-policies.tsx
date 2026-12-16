'use client';

import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Gauge, Pencil, Server, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useState } from 'react';
import { toast } from 'sonner';
import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import {
  PerformanceService,
  type PerformancePolicy,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';
import { NodeAssignmentDialog } from './node-assignment-dialog';
import { performancePoliciesQueryKey } from './policy-editor';

type Action = { type: 'assign' | 'delete'; policy: PerformancePolicy };

export function NodePolicies() {
  const t = useTranslations('performancePolicies');
  const client = useQueryClient();
  const query = useQuery({
    queryKey: performancePoliciesQueryKey,
    queryFn: () => PerformanceService.list(),
  });
  const [action, setAction] = useState<Action>();
  const [deleting, setDeleting] = useState(false);
  const policies = [...(query.data?.policies ?? [])].sort(
    (left, right) => Number(right.is_default) - Number(left.is_default),
  );
  const nodes = query.data?.nodes ?? [];
  const defaultId = policies.find((policy) => policy.is_default)?.id;
  const counts = new Map<number, number>();
  for (const { policy_id } of nodes) {
    const effectiveId = policy_id ?? defaultId;
    if (effectiveId !== undefined) {
      counts.set(effectiveId, (counts.get(effectiveId) ?? 0) + 1);
    }
  }

  function complete() {
    setAction(undefined);
    void client.invalidateQueries({ queryKey: performancePoliciesQueryKey });
  }

  async function remove(policy: PerformancePolicy) {
    setDeleting(true);
    try {
      await PerformanceService.remove(policy.id);
      toast.success(t('deleted'));
      complete();
    } catch (error) {
      toast.error(getErrorMessage(error, t('operationFailed')));
    } finally {
      setDeleting(false);
    }
  }

  return (
    <>
      {query.isPending && <Skeleton className='h-28 w-full' />}
      {query.isError && (
        <div className='rounded-lg border border-dashed p-6'>
          <ErrorInline
            message={getErrorMessage(query.error, t('loadFailed'))}
            onRetry={() => void query.refetch()}
          />
        </div>
      )}
      {query.isSuccess && policies.length === 0 && (
        <EmptyStateWithBorder icon={Gauge} description={t('empty')} />
      )}
      <div className='grid gap-3 xl:grid-cols-2'>
        {policies.map((policy) => (
          <Card key={policy.id}>
            <CardHeader>
              <CardTitle className='flex flex-wrap items-center gap-2 break-all'>
                {policy.name}
                {policy.is_default && (
                  <Badge variant='secondary'>{t('defaultPolicy')}</Badge>
                )}
              </CardTitle>
              <CardDescription>
                {policy.is_default
                  ? t('defaultCount', { count: counts.get(policy.id) ?? 0 })
                  : t('assignedCount', { count: counts.get(policy.id) ?? 0 })}
              </CardDescription>
              <CardAction>
                <ListActions align='end'>
                  <ListActionButton
                    icon={Pencil}
                    label={t('edit')}
                    href={`/performance/editor?id=${policy.id}`}
                  />
                  {!policy.is_default && (
                    <ListActionButton
                      icon={Trash2}
                      label={t('delete')}
                      tone='destructive'
                      onClick={() => setAction({ type: 'delete', policy })}
                    />
                  )}
                </ListActions>
              </CardAction>
            </CardHeader>
            <CardContent className='flex flex-wrap items-center justify-between gap-3'>
              <p className='text-sm text-muted-foreground'>
                {policy.settings.threads_auto
                  ? t('automaticSummary')
                  : `${t('threadCount', { count: Number(policy.settings.threads) })} · ${t('poolSize', { count: Number(policy.settings.upstream_keepalive_pool_size) })}`}
              </p>
              {policy.is_default ? (
                <p className='text-sm text-muted-foreground'>
                  {t('defaultDescription')}
                </p>
              ) : (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => setAction({ type: 'assign', policy })}
                >
                  <Server data-icon='inline-start' />
                  {t('assign')}
                </Button>
              )}
            </CardContent>
          </Card>
        ))}
      </div>

      {action?.type === 'assign' && (
        <NodeAssignmentDialog
          policy={action.policy}
          policies={policies}
          nodes={nodes}
          onClose={() => setAction(undefined)}
          onSaved={complete}
        />
      )}
      {action?.type === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && !deleting && setAction(undefined)}
          title={t('deleteTitle', { name: action.policy.name })}
          description={t('deleteDescription')}
          confirmLabel={t('delete')}
          cancelLabel={t('cancel')}
          loading={deleting}
          onConfirm={() => remove(action.policy)}
        />
      )}
    </>
  );
}
