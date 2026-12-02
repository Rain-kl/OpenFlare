'use client';

import Link from 'next/link';
import { Suspense } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useRouter, useSearchParams } from 'next/navigation';
import { ArrowLeft, FileText } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  StatusBadge,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { PagesService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import { projectQueryKey } from '../components/pages-utils';
import { DeploymentsTab } from './tabs/deployments-tab';
import { SettingsTab } from './tabs/settings-tab';

type PagesDetailTab = 'deployments' | 'settings';

function resolveTab(value: string | null): PagesDetailTab {
  if (value === 'settings') return 'settings';
  return 'deployments';
}

function PagesDetailPageFallback() {
  return (
    <div className='flex w-full flex-col gap-6 px-1 py-6'>
      <Skeleton className='h-8 w-32' />
      <Skeleton className='h-12 w-full max-w-xl' />
      <Skeleton className='h-10 w-64' />
      <Skeleton className='h-64 w-full' />
    </div>
  );
}

function PagesDetailRoute() {
  const t = useTranslations('pages');
  const searchParams = useSearchParams();
  const router = useRouter();

  const rawProjectId = searchParams.get('id')?.trim() ?? '';
  const projectId = Number(rawProjectId);
  const validProjectId =
    rawProjectId !== '' && Number.isInteger(projectId) && projectId > 0;
  const tab = resolveTab(searchParams.get('tab'));

  const projectQuery = useQuery({
    queryKey: projectQueryKey(projectId),
    queryFn: () => PagesService.getProject(projectId),
    enabled: validProjectId,
    refetchInterval: ({ state: { data } }) =>
      data?.active_deployment_id &&
      data.ofpd_deployment_id !== undefined &&
      data.ofpd_deployment_id !== data.active_deployment_id
        ? 5000
        : false,
  });

  const handleTabChange = (value: string) => {
    const next = resolveTab(value);
    const params = new URLSearchParams();
    params.set('id', String(projectId));
    if (next === 'settings') {
      params.set('tab', 'settings');
    }
    router.replace(`/pages/detail?${params.toString()}`);
  };

  if (!validProjectId) {
    return (
      <PageContainer>
        <EmptyStateWithBorder description={t('detail.invalidId')} />
      </PageContainer>
    );
  }

  if (projectQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={FileText}
          description={t('detail.loading')}
        />
      </PageContainer>
    );
  }

  if (projectQuery.isError && !projectQuery.data) {
    return (
      <PageContainer>
        <div className='rounded-lg border border-dashed p-4'>
          <ErrorInline
            message={getErrorMessage(
              projectQuery.error,
              t('detail.loadFailed'),
            )}
            onRetry={() => void projectQuery.refetch()}
          />
        </div>
      </PageContainer>
    );
  }

  const project = projectQuery.data;
  if (!project) {
    return (
      <PageContainer className='gap-4'>
        <Button variant='ghost' size='sm' className='w-fit' asChild>
          <Link href='/pages'>
            <ArrowLeft data-icon='inline-start' />
            {t('detail.back')}
          </Link>
        </Button>
        <EmptyStateWithBorder description={t('detail.notFound')} />
      </PageContainer>
    );
  }

  const deliveryStatus =
    project.active_deployment_id && project.ofpd_deployment_id !== undefined
      ? project.ofpd_deployment_id === project.active_deployment_id
        ? 'ready'
        : 'pending'
      : undefined;
  const deliveryLabel =
    deliveryStatus === 'ready'
      ? t('detail.ofpdReady')
      : project.ofpd_deployment_id
        ? t('detail.ofpdPrevious', { id: project.ofpd_deployment_id })
        : t('detail.ofpdPending');

  return (
    <PageContainer>
      <div className='flex flex-col gap-4'>
        <Button variant='ghost' size='sm' className='self-start' asChild>
          <Link href='/pages'>
            <ArrowLeft data-icon='inline-start' />
            {t('detail.back')}
          </Link>
        </Button>
        <div className='flex flex-col gap-3 lg:flex-row lg:items-start lg:justify-between'>
          <div className='flex flex-col gap-2'>
            <div className='flex flex-wrap items-center gap-2'>
              <FileText className='size-5 text-primary' />
              <h1 className='text-2xl font-semibold tracking-tight'>
                {project.name}
              </h1>
              <Badge variant={project.enabled ? 'secondary' : 'outline'}>
                {project.enabled ? t('enabled') : t('disabled')}
              </Badge>
              {deliveryStatus && (
                <StatusBadge
                  tone={deliveryStatus === 'ready' ? 'success' : 'warning'}
                >
                  {deliveryLabel}
                </StatusBadge>
              )}
            </div>
            <p className='text-sm text-muted-foreground'>
              {project.slug} ·{' '}
              {t('detail.deploymentCount', { count: project.deployment_count })}
            </p>
          </div>
        </div>
      </div>

      <Tabs value={tab} onValueChange={handleTabChange} className='w-full'>
        <TabsList variant='line' className='mb-6 inline-flex w-fit gap-8'>
          <TabsTrigger
            value='deployments'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('detail.tabDeployments')}
          </TabsTrigger>
          <TabsTrigger
            value='settings'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('detail.tabSettings')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='deployments' className='focus-visible:outline-none'>
          <DeploymentsTab project={project} />
        </TabsContent>

        <TabsContent value='settings' className='focus-visible:outline-none'>
          <SettingsTab project={project} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}

export default function PagesDetailPage() {
  return (
    <Suspense fallback={<PagesDetailPageFallback />}>
      <PagesDetailRoute />
    </Suspense>
  );
}
