'use client';

import { useMemo, useState } from 'react';
import Link from 'next/link';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Loader2, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingState,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { type WAFIPGroup, WafService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';
import { buildIPGroupPayloadFromGroup } from '@/lib/utils/ip-group';

function groupsContainingIp(groups: WAFIPGroup[], ip: string) {
  const target = ip.trim();
  if (!target) return [];
  return groups.filter((group) =>
    (group.ip_list ?? []).some((entry) => entry.trim() === target),
  );
}

/**
 * Inline panel content for adding an IP address to enabled manual WAF IP groups
 * and removing it from existing manual memberships.
 */
export function IPGroupQuickAddBody({
  ip,
  enabled = true,
  onMutated,
}: {
  ip: string;
  enabled?: boolean;
  onMutated?: () => void;
}) {
  const t = useTranslations('accessLogs.analysis');
  const tGroup = useTranslations('ipGroups');
  const queryClient = useQueryClient();
  const [selectedGroupId, setSelectedGroupId] = useState<string>('');
  const targetIp = ip.trim();

  const groupsQuery = useQuery({
    queryKey: ['openflare', 'waf', 'ip-groups'],
    queryFn: () => WafService.listIPGroups(),
    enabled: enabled && targetIp !== '',
  });

  const groups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data]);
  const matchedGroups = useMemo(
    () => groupsContainingIp(groups, targetIp),
    [groups, targetIp],
  );
  const manualGroups = useMemo(
    () =>
      groups.filter(
        (group) =>
          group.type === 'manual' &&
          !group.builtin_key &&
          group.enabled !== false,
      ),
    [groups],
  );
  const addableGroups = useMemo(
    () =>
      manualGroups.filter(
        (group) =>
          !(group.ip_list ?? []).some((entry) => entry.trim() === targetIp),
      ),
    [manualGroups, targetIp],
  );

  const updateMutation = useMutation({
    mutationFn: async ({
      group,
      nextList,
    }: {
      group: WAFIPGroup;
      nextList: string[];
    }) =>
      WafService.updateIPGroup(
        group.id,
        buildIPGroupPayloadFromGroup(group, nextList),
      ),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: ['openflare', 'waf', 'ip-groups'],
        }),
        queryClient.invalidateQueries({
          queryKey: ['openflare', 'access-logs', 'ip-profiles'],
        }),
        queryClient.invalidateQueries({ queryKey: ['waf-ip-groups'] }),
        queryClient.invalidateQueries({
          queryKey: ['openflare', 'waf', 'rule-groups'],
        }),
      ]);
      onMutated?.();
    },
  });

  const handleAdd = async () => {
    const groupId = Number.parseInt(selectedGroupId, 10);
    const group = addableGroups.find((item) => item.id === groupId);
    if (!group) {
      toast.error(t('selectGroup'));
      return;
    }
    try {
      await updateMutation.mutateAsync({
        group,
        nextList: [...(group.ip_list ?? []), targetIp],
      });
      toast.success(t('added', { ip: targetIp, name: group.name }));
      setSelectedGroupId('');
    } catch (error) {
      toast.error(getErrorMessage(error, t('addFailed')));
    }
  };

  const handleRemove = async (group: WAFIPGroup) => {
    try {
      await updateMutation.mutateAsync({
        group,
        nextList: (group.ip_list ?? []).filter(
          (entry) => entry.trim() !== targetIp,
        ),
      });
      toast.success(t('removed', { name: group.name, ip: targetIp }));
    } catch (error) {
      toast.error(getErrorMessage(error, t('removeFailed')));
    }
  };

  if (groupsQuery.isLoading) {
    return <LoadingState title={t('loadingGroups')} />;
  }

  if (groupsQuery.isError) {
    return (
      <ErrorInline
        message={getErrorMessage(groupsQuery.error, t('loadGroupsFailed'))}
        onRetry={() => void groupsQuery.refetch()}
      />
    );
  }

  return (
    <div className='space-y-3'>
      {matchedGroups.length > 0 ? (
        <div className='space-y-2 rounded-lg border border-dashed p-2.5'>
          <p className='text-xs font-medium text-foreground'>
            {t('alreadyIn')}
          </p>
          <p className='text-xs text-muted-foreground'>{t('alreadyInHint')}</p>
          <div className='space-y-1.5'>
            {matchedGroups.map((group) => (
              <div
                key={group.id}
                className='flex items-center justify-between gap-2 rounded-md border border-dashed px-2.5 py-1.5'
              >
                <div className='min-w-0'>
                  <p className='truncate text-xs font-medium'>{group.name}</p>
                  <p className='text-[11px] text-muted-foreground tabular-nums'>
                    {t('entryCount', {
                      type: tGroup(`types.${group.type}`),
                      count: group.ip_list?.length ?? 0,
                    })}
                  </p>
                </div>
                {group.type === 'manual' && !group.builtin_key ? (
                  <ListActions align='end' className='shrink-0'>
                    <ListActionButton
                      icon={updateMutation.isPending ? Loader2 : Trash2}
                      label={t('delete')}
                      tone='destructive'
                      loading={updateMutation.isPending}
                      data-testid={`ip-group-remove-${group.id}`}
                      onClick={() => void handleRemove(group)}
                    />
                  </ListActions>
                ) : (
                  <Badge variant='outline' className='shrink-0 text-[10px]'>
                    {t('cannotDelete')}
                  </Badge>
                )}
              </div>
            ))}
          </div>
        </div>
      ) : (
        <p className='text-xs text-muted-foreground'>{t('notInAny')}</p>
      )}

      <div className='space-y-2'>
        <p className='text-xs font-medium'>{t('addToOther')}</p>
        {addableGroups.length === 0 ? (
          <div className='space-y-1.5'>
            <p className='text-xs text-muted-foreground'>{t('noWritable')}</p>
            {manualGroups.length === 0 && (
              <Button variant='link' size='xs' className='h-auto px-0' asChild>
                <Link href='/ip-groups/editor'>{t('createManualGroup')}</Link>
              </Button>
            )}
          </div>
        ) : (
          <div className='flex flex-wrap items-center gap-2'>
            <Select
              value={selectedGroupId}
              onValueChange={setSelectedGroupId}
              disabled={updateMutation.isPending}
            >
              <SelectTrigger
                size='sm'
                className='min-w-0 flex-1 text-xs'
                aria-label={t('selectManual')}
                data-testid='ip-group-quick-select'
              >
                <SelectValue placeholder={t('selectManual')} />
              </SelectTrigger>
              <SelectContent>
                {addableGroups.map((group) => (
                  <SelectItem
                    key={group.id}
                    value={String(group.id)}
                    data-testid={`ip-group-option-${group.id}`}
                  >
                    {group.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              type='button'
              size='sm'
              variant='secondary'
              data-testid='ip-group-quick-submit'
              onClick={() => void handleAdd()}
              disabled={!selectedGroupId || updateMutation.isPending}
            >
              {updateMutation.isPending && (
                <Loader2 className='size-3.5 animate-spin' />
              )}
              {t('joinSelected')}
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
