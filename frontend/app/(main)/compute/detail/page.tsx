'use client';

import { Suspense } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, Cpu } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  ComputeService,
  computeProjectKey,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

import { DeploymentsTab } from './tabs/deployments-tab';
import { DomainsTab } from './tabs/domains-tab';
import { MetricsTab } from './tabs/metrics-tab';
import { OverviewTab } from './tabs/overview-tab';

const sections = ['overview', 'deployments', 'domains', 'metrics'] as const;

function Detail() {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const router = useRouter();
  const params = useSearchParams();
  const id = Number(params.get('id'));
  const valid = Number.isSafeInteger(id) && id > 0;
  const tab =
    sections.find((section) => section === params.get('tab')) ?? 'overview';
  const query = useQuery({
    queryKey: computeProjectKey(id),
    queryFn: () => ComputeService.getProject(id),
    enabled: valid,
  });
  const project = query.data;

  return (
    <PageContainer>
      <Button asChild variant='ghost' size='sm' className='self-start'>
        <Link href='/compute'>
          <ArrowLeft data-icon='inline-start' />
          {t('back')}
        </Link>
      </Button>
      {!valid ? (
        <EmptyStateWithBorder description={t('invalidProject')} />
      ) : query.isLoading ? (
        <LoadingStateWithBorder />
      ) : !project ? (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <>
          <PageHeader
            icon={Cpu}
            title={project.name}
            badge={
              <StatusBadge
                tone={project.active_deployment_id ? 'success' : 'neutral'}
              >
                {t(project.active_deployment_id ? 'active' : 'unpublished')}
              </StatusBadge>
            }
          />
          <Tabs
            value={tab}
            onValueChange={(value) =>
              router.replace(`/compute/detail?id=${id}&tab=${value}`, {
                scroll: false,
              })
            }
          >
            <TabsList
              variant='line'
              className='mb-4 h-auto flex-wrap justify-start'
            >
              {sections.map((section) => (
                <TabsTrigger key={section} value={section}>
                  {t(section)}
                </TabsTrigger>
              ))}
            </TabsList>
            <TabsContent value='overview'>
              <OverviewTab project={project} />
            </TabsContent>
            <TabsContent value='deployments'>
              <DeploymentsTab project={project} />
            </TabsContent>
            <TabsContent value='domains'>
              <DomainsTab project={project} />
            </TabsContent>
            <TabsContent value='metrics'>
              <MetricsTab projectId={project.id} />
            </TabsContent>
          </Tabs>
        </>
      )}
    </PageContainer>
  );
}

export default function ComputeDetailPage() {
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder />
        </PageContainer>
      }
    >
      <Detail />
    </Suspense>
  );
}
