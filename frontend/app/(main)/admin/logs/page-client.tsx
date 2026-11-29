'use client';

import dynamic from 'next/dynamic';
import { Activity, BarChart3, Terminal } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { PageContainer, PageHeader } from '@/components/common';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';

const tabFallback = (
  <div className='h-64 animate-pulse rounded-lg border border-dashed bg-muted/20' />
);

const AccessAnalytics = dynamic(
  () =>
    import('./components/access-analytics').then((mod) => mod.AccessAnalytics),
  { loading: () => tabFallback },
);

const AccessLogs = dynamic(
  () => import('./components/access-logs').then((mod) => mod.AccessLogs),
  { loading: () => tabFallback },
);

const AppLogs = dynamic(
  () => import('./components/app-logs').then((mod) => mod.AppLogs),
  { loading: () => tabFallback },
);

export function LogsPageClient() {
  const t = useTranslations('admin.logs');
  return (
    <PageContainer className='flex h-full flex-col space-y-6'>
      <PageHeader icon={Terminal} title={t('pageTitle')} />
      {/* Tabs Layout */}
      <Tabs defaultValue='analytics' className='w-full'>
        <TabsList variant='line' className='w-fit inline-flex gap-8 mb-6'>
          <TabsTrigger
            value='analytics'
            className='px-0 pb-2 text-xs font-semibold flex items-center gap-1.5'
          >
            <BarChart3 className='size-3.5' />
            {t('accessAnalytics')}
          </TabsTrigger>
          <TabsTrigger
            value='access'
            className='px-0 pb-2 text-xs font-semibold flex items-center gap-1.5'
          >
            <Activity className='size-3.5' />
            {t('userAccessLogs')}
          </TabsTrigger>
          <TabsTrigger
            value='app'
            className='px-0 pb-2 text-xs font-semibold flex items-center gap-1.5'
          >
            <Terminal className='size-3.5' />
            {t('appRuntimeLogs')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='analytics' className='mt-0 outline-none flex-1'>
          <AccessAnalytics />
        </TabsContent>
        <TabsContent value='access' className='mt-0 outline-none flex-1'>
          <AccessLogs />
        </TabsContent>
        <TabsContent value='app' className='mt-0 outline-none flex-1'>
          <AppLogs />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
