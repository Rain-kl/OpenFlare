'use client';

import { Suspense } from 'react';
import { Gauge, Plus } from 'lucide-react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useTranslations } from 'next-intl';
import { PageContainer, PageHeader } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { NodePolicies } from './components/node-policies';
import { SitePolicies } from './components/site-policies';

function PolicyTabs() {
  const t = useTranslations('performancePolicies');
  const router = useRouter();
  const site = useSearchParams().get('scope') === 'site';
  return (
    <PageContainer>
      <PageHeader
        icon={Gauge}
        title={t('title')}
        description={site ? t('siteDescription') : t('description')}
        actions={
          <Button asChild>
            <Link
              href={
                site ? '/performance/editor?scope=site' : '/performance/editor'
              }
            >
              <Plus data-icon='inline-start' />
              {t('create')}
            </Link>
          </Button>
        }
      />
      <Tabs
        value={site ? 'site' : 'node'}
        onValueChange={(scope) =>
          router.replace(
            scope === 'site' ? '/performance?scope=site' : '/performance',
          )
        }
      >
        <TabsList variant='line' className='mb-4'>
          <TabsTrigger value='node'>{t('nodeTab')}</TabsTrigger>
          <TabsTrigger value='site' data-testid='performance-site-tab'>
            {t('siteTab')}
          </TabsTrigger>
        </TabsList>
        <TabsContent value='node'>
          <NodePolicies />
        </TabsContent>
        <TabsContent value='site'>
          <SitePolicies />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
export default function PerformancePage() {
  return (
    <Suspense fallback={<Skeleton className='h-40 w-full' />}>
      <PolicyTabs />
    </Suspense>
  );
}
