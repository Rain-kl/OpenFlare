'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';
import { WafService, type WAFIPGroupPayload } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

export const groupKey = ['openflare', 'waf', 'ip-groups'];

export function useGroup(id: number, countries = false) {
  return useQuery({
    queryKey: [...groupKey, id, countries],
    queryFn: () => WafService.getIPGroup(id, countries),
    enabled: Number.isSafeInteger(id) && id > 0,
    retry: false,
  });
}

export function useInvalidateGroups() {
  const client = useQueryClient();
  return async () =>
    Promise.all([
      client.invalidateQueries({ queryKey: groupKey }),
      client.invalidateQueries({
        queryKey: ['openflare', 'access-logs', 'ip-profiles'],
      }),
      client.invalidateQueries({ queryKey: ['waf-ip-groups'] }),
      client.invalidateQueries({
        queryKey: ['openflare', 'waf', 'rule-groups'],
      }),
    ]);
}

export function useSaveGroup() {
  const t = useTranslations('ipGroups');
  const invalidate = useInvalidateGroups();
  return useMutation({
    mutationFn: ({
      id,
      payload,
    }: {
      id?: number;
      payload: WAFIPGroupPayload;
    }) =>
      id
        ? WafService.updateIPGroup(id, payload)
        : WafService.createIPGroup(payload),
    onSuccess: async (_group, { id }) => {
      toast.success(id ? t('updated') : t('created'));
      await invalidate();
    },
    onError: (error) =>
      toast.error(getErrorMessage(error, t('operationFailed'))),
  });
}
