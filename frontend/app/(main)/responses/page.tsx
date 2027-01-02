'use client';

import { Suspense, useMemo } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { useQuery } from '@tanstack/react-query';
import { MessageSquareText } from 'lucide-react';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { useAuth } from '@/components/providers/auth-provider';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { OptionService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import { SiteAuthPageTab } from './components/site-auth-page-tab';
import { ErrorPageTab } from './components/error-page-tab';
import { OfflinePageTab } from './components/offline-page-tab';
import { PoWPageTab } from './components/pow-page-tab';
import { WafBlockPageTab } from './components/waf-block-page-tab';
import { useTranslations } from 'next-intl';

import { OPTIONS_QUERY_KEY, optionsToMap } from './components/shared';

type ResponseTab = 'error' | 'block' | 'offline' | 'pow' | 'site-auth';

function resolveTab(tabParam: string | null): ResponseTab {
  if (
    tabParam === 'block' ||
    tabParam === 'offline' ||
    tabParam === 'pow' ||
    tabParam === 'site-auth'
  ) {
    return tabParam;
  }
  return 'error';
}

function ResponsesPageContent() {
  const t = useTranslations('responses');
  const { user, loading: authLoading } = useAuth();
  const router = useRouter();
  const searchParams = useSearchParams();

  const activeTab = resolveTab(searchParams.get('tab'));

  const handleTabChange = (value: string) => {
    const nextTab = resolveTab(value);
    const params = new URLSearchParams(searchParams.toString());
    if (nextTab === 'error') {
      params.delete('tab');
    } else {
      params.set('tab', nextTab);
    }
    const query = params.toString();
    router.replace(query ? `/responses?${query}` : '/responses', {
      scroll: false,
    });
  };

  const optionsQuery = useQuery({
    queryKey: OPTIONS_QUERY_KEY,
    queryFn: () => OptionService.list(),
    enabled: !!user?.is_admin,
  });

  const optionMap = useMemo(
    () => optionsToMap(optionsQuery.data ?? []),
    [optionsQuery.data],
  );

  if (authLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={MessageSquareText}
          description={t('loadingPermission')}
        />
      </PageContainer>
    );
  }

  if (!user?.is_admin) {
    return (
      <PageContainer>
        <EmptyStateWithBorder
          icon={MessageSquareText}
          title={t('forbidden')}
          description={t('forbiddenSettings')}
        />
      </PageContainer>
    );
  }

  if (optionsQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder
          icon={MessageSquareText}
          description={t('loadingConfig')}
        />
      </PageContainer>
    );
  }

  if (optionsQuery.isError) {
    return (
      <PageContainer>
        <ErrorInline
          message={getErrorMessage(optionsQuery.error, t('loadFailed'))}
          onRetry={() => void optionsQuery.refetch()}
        />
      </PageContainer>
    );
  }

  if (!optionsQuery.data) return null;

  return (
    <PageContainer>
      <PageHeader
        icon={MessageSquareText}
        title={t('title')}
        description={t('subtitle')}
      />

      <Tabs
        value={activeTab}
        onValueChange={handleTabChange}
        className='w-full'
      >
        <TabsList variant='line' className='mb-6 inline-flex w-fit gap-8'>
          <TabsTrigger
            value='error'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('errorPage')}
          </TabsTrigger>
          <TabsTrigger
            value='block'
            data-testid='responses-tab-block'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('blockPage')}
          </TabsTrigger>
          <TabsTrigger
            value='offline'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('offlinePage')}
          </TabsTrigger>
          <TabsTrigger value='pow' className='px-0 pb-2 text-xs font-semibold'>
            {t('powPage')}
          </TabsTrigger>
          <TabsTrigger
            value='site-auth'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('siteAuthPage')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='error' className='focus-visible:outline-none'>
          <ErrorPageTab optionMap={optionMap} />
        </TabsContent>

        <TabsContent value='block' className='focus-visible:outline-none'>
          <WafBlockPageTab optionMap={optionMap} />
        </TabsContent>

        <TabsContent value='offline' className='focus-visible:outline-none'>
          <OfflinePageTab optionMap={optionMap} />
        </TabsContent>

        <TabsContent value='pow' className='focus-visible:outline-none'>
          <PoWPageTab optionMap={optionMap} />
        </TabsContent>
        <TabsContent value='site-auth' className='focus-visible:outline-none'>
          <SiteAuthPageTab optionMap={optionMap} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}

export default function ResponsesPage() {
  const t = useTranslations('responses');
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder
            icon={MessageSquareText}
            description={t('loadingPage')}
          />
        </PageContainer>
      }
    >
      <ResponsesPageContent />
    </Suspense>
  );
}
