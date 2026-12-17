'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import Link from 'next/link';
import { useFormatter, useTranslations } from 'next-intl';
import { useState } from 'react';
import { toast } from 'sonner';
import { ErrorInline, SectionCard } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import {
  SitePerformanceService,
  sitePerformanceQueryKey,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';
import { proxyRouteFormIds } from '../helpers';

export function PerformanceSection({ siteId }: { siteId: number }) {
  const t = useTranslations('performancePolicies');
  const format = useFormatter();
  const client = useQueryClient();
  const [draft, setDraft] = useState<number>();
  const query = useQuery({
    queryKey: sitePerformanceQueryKey,
    queryFn: () => SitePerformanceService.list(),
  });
  const save = useMutation({
    mutationFn: (id: number) => SitePerformanceService.assign(id, [siteId]),
    onSuccess: async () => {
      toast.success(t('siteSaved'));
      await client.invalidateQueries({ queryKey: sitePerformanceQueryKey });
      setDraft(undefined);
    },
    onError: (error) =>
      toast.error(getErrorMessage(error, t('operationFailed'))),
  });
  if (query.isPending) return <Skeleton className='h-32 w-full' />;
  const site = query.data?.sites.find((s) => s.id === siteId);
  if (query.isError || !site)
    return (
      <ErrorInline
        message={getErrorMessage(query.error, t('loadFailed'))}
        onRetry={() => void query.refetch()}
      />
    );
  const value = draft ?? site.policy_id;
  const policy = query.data.policies.find((p) => p.id === value);
  const canSave =
    !save.isPending && value !== site.policy_id && (value === 0 || !!policy);
  return (
    <SectionCard
      title={t('siteTab')}
      description={t('siteDescription')}
      action={
        <Button asChild variant='ghost' size='sm'>
          <Link href='/performance?scope=site'>{t('manage')}</Link>
        </Button>
      }
    >
      <form
        id={proxyRouteFormIds.performance}
        onSubmit={(event) => {
          event.preventDefault();
          if (canSave) save.mutate(value);
        }}
        className='flex flex-wrap items-center gap-3'
      >
        <Select
          value={String(value)}
          disabled={save.isPending}
          onValueChange={(v) => setDraft(Number(v))}
        >
          <SelectTrigger
            aria-label={t('siteTab')}
            className='w-full sm:w-80'
            data-testid='site-policy'
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value='0' data-testid='site-policy-0'>
              {t('inherit')}
            </SelectItem>
            {query.data.policies.map((p) => (
              <SelectItem
                key={p.id}
                value={String(p.id)}
                data-testid={'site-policy-' + p.id}
              >
                {p.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          disabled={!canSave}
          type='submit'
          data-testid='site-policy-save'
        >
          {t('save')}
        </Button>
      </form>
      {policy && !!policy.settings.rules?.length && (
        <Link
          href={'/performance/editor?scope=site&id=' + policy.id}
          className='mt-4 inline-flex text-sm text-primary underline-offset-4 hover:underline'
        >
          {t('conditions.count', { count: policy.settings.rules.length })}
        </Link>
      )}
      {policy && (
        <dl className='mt-4 grid gap-x-8 sm:grid-cols-2'>
          {query.data.parameters.map(({ key, choices }) => {
            const setting = policy.settings[key];
            let display = t('inherit');
            if (typeof setting === 'number') {
              if (key.endsWith('_timeout'))
                display = format.number(setting, {
                  style: 'unit',
                  unit: 'second',
                });
              else if (key === 'cache_max_object_mib')
                display = setting + ' MiB';
              else display = String(setting);
            } else if (
              setting !== undefined &&
              (choices || typeof setting === 'boolean')
            ) {
              display = t('choices.' + String(setting));
            }
            return (
              <div
                key={key}
                className='flex justify-between gap-3 border-b border-dashed py-2 text-sm'
              >
                <dt>{t('fields.' + key + '.label')}</dt>
                <dd
                  className={
                    setting === undefined
                      ? 'text-muted-foreground'
                      : 'font-medium tabular-nums'
                  }
                >
                  {display}
                </dd>
              </div>
            );
          })}
        </dl>
      )}
    </SectionCard>
  );
}
