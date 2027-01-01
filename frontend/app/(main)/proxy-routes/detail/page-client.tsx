'use client';

import { useCallback, useEffect, useState } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';

import {
  EmptyStateWithBorder,
  ErrorInline,
  PageContainer,
} from '@/components/common';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import type {
  ProxyRouteConfigSection,
  ProxyRouteItem,
} from '@/lib/services/openflare';
import { ProxyRouteService } from '@/lib/services/openflare';

import { useTranslations } from 'next-intl';

import {
  getProxyRouteConfigSection,
  getProxyRouteConfigSections,
} from '../components/helpers';
import { AuthSection } from './components/auth-section';
import { CacheSection } from './components/cache-section';
import { DomainSection } from './components/domain-section';
import { PerformanceSection } from './components/performance-section';
import { LimitsSection } from './components/limits-section';
import { ProxySection } from './components/proxy-section';
import { PoWSection } from './components/pow-section';
import { RouteHeader } from './components/route-header';
import { WafSection } from './components/waf-section';

export function ProxyRouteDetailPageClient() {
  const t = useTranslations('proxyRoutes');
  const router = useRouter();
  const searchParams = useSearchParams();
  const routeId = Number(searchParams.get('id'));
  const activeSection = getProxyRouteConfigSection(searchParams.get('section'));
  const hasValidId = Number.isFinite(routeId) && routeId > 0;

  const [route, setRoute] = useState<ProxyRouteItem | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const handleSectionChange = useCallback(
    (section: ProxyRouteConfigSection) => {
      const params = new URLSearchParams(searchParams.toString());
      params.set('section', section);
      router.replace(`/proxy-routes/detail?${params.toString()}`);
    },
    [router, searchParams],
  );

  const handleRouteUpdate = useCallback((updatedRoute: ProxyRouteItem) => {
    setRoute(updatedRoute);
  }, []);

  const fetchRoute = useCallback(async () => {
    if (!hasValidId) {
      setLoading(false);
      setRoute(null);
      setLoadError(null);
      return;
    }

    setLoading(true);
    setLoadError(null);

    try {
      const data = await ProxyRouteService.getById(routeId);
      setRoute(data);
    } catch (error) {
      setRoute(null);
      setLoadError(error instanceof Error ? error.message : t('unknownError'));
    } finally {
      setLoading(false);
    }
  }, [hasValidId, routeId, t]);

  useEffect(() => {
    void fetchRoute();
  }, [fetchRoute]);

  if (!hasValidId) {
    return (
      <PageContainer>
        <ErrorInline message={t('missingId')} />
      </PageContainer>
    );
  }

  if (loading) {
    return (
      <PageContainer>
        <Skeleton className='h-8 w-48' />
        <Skeleton className='h-10 w-full max-w-xl' />
        <Skeleton className='h-64 w-full' />
      </PageContainer>
    );
  }

  if (loadError) {
    return (
      <PageContainer>
        <ErrorInline message={loadError} onRetry={() => void fetchRoute()} />
      </PageContainer>
    );
  }

  if (!route) {
    return (
      <PageContainer>
        <EmptyStateWithBorder
          title={t('notFound')}
          description={t('notFoundDesc')}
        />
      </PageContainer>
    );
  }

  const sectionProps = {
    route,
    onRouteUpdate: handleRouteUpdate,
  };

  return (
    <PageContainer>
      <RouteHeader route={route} />

      <Tabs
        value={activeSection}
        onValueChange={(value) =>
          handleSectionChange(value as ProxyRouteConfigSection)
        }
        className='w-full'
      >
        <TabsList
          variant='line'
          className='mb-6 max-w-full flex-wrap justify-start gap-x-6 gap-y-2 group-data-[orientation=horizontal]/tabs:h-auto'
        >
          {getProxyRouteConfigSections(t).map((section) => (
            <TabsTrigger
              key={section.key}
              value={section.key}
              className='h-8 flex-none px-0 pb-2 text-xs font-semibold'
            >
              {section.label}
            </TabsTrigger>
          ))}
        </TabsList>

        <TabsContent value='domains' className='focus-visible:outline-none'>
          <DomainSection {...sectionProps} />
        </TabsContent>
        <TabsContent value='limits' className='focus-visible:outline-none'>
          <LimitsSection {...sectionProps} />
        </TabsContent>
        <TabsContent value='proxy' className='focus-visible:outline-none'>
          <ProxySection {...sectionProps} />
        </TabsContent>
        <TabsContent value='performance' className='focus-visible:outline-none'>
          <PerformanceSection key={route.id} siteId={route.id} />
        </TabsContent>
        <TabsContent value='cache' className='focus-visible:outline-none'>
          <CacheSection {...sectionProps} />
        </TabsContent>
        <TabsContent value='waf' className='focus-visible:outline-none'>
          <WafSection route={route} />
        </TabsContent>
        <TabsContent value='auth' className='focus-visible:outline-none'>
          <AuthSection {...sectionProps} />
        </TabsContent>
        <TabsContent value='pow' className='focus-visible:outline-none'>
          <PoWSection route={route} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
