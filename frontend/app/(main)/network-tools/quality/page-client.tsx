'use client';

import Link from 'next/link';
import { useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import {
  Calculator,
  Crosshair,
  Database,
  Gauge,
  RefreshCw,
  Settings,
} from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorDisplay,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { usePublicConfig } from '@/hooks/use-public-config';
import { cn } from '@/lib/utils';

import { DatasetsTab } from './components/datasets-tab';
import { ProbeTargetsTab } from './components/probe-targets-tab';
import { QualityMatrixTab } from './components/quality-matrix-tab';
import { QualityPredictorTab } from './components/quality-predictor-tab';

type QualityTabValue = 'matrix' | 'predictor' | 'targets' | 'datasets';

export function NetworkToolsQualityPageClient() {
  const t = useTranslations('networkTools');
  const queryClient = useQueryClient();
  const { config, loading, error } = usePublicConfig();

  const [tab, setTab] = useState<QualityTabValue>('matrix');
  const [refreshNonce, setRefreshNonce] = useState(0);

  if (loading) {
    return (
      <PageContainer>
        <PageHeader icon={Gauge} title={t('quality.title')} />
        <LoadingStateWithBorder
          icon={Gauge}
          description={t('common.loading')}
        />
      </PageContainer>
    );
  }

  if (error && !config) {
    return (
      <PageContainer>
        <PageHeader icon={Gauge} title={t('quality.title')} />
        <ErrorDisplay
          error={error}
          onRetry={() =>
            void queryClient.invalidateQueries({ queryKey: ['public-config'] })
          }
        />
      </PageContainer>
    );
  }

  const isQualityEnabled = config?.network_quality_enabled === 'true';
  if (!isQualityEnabled) {
    return (
      <PageContainer>
        <PageHeader icon={Gauge} title={t('quality.title')} />
        <EmptyStateWithBorder
          icon={Gauge}
          title={t('quality.disabled.title')}
          description={t('quality.disabled.description')}
          action={
            <Button asChild variant='outline' size='sm'>
              <Link href='/admin/settings?tab=openflare-ops'>
                <Settings className='mr-1.5 size-3.5' />
                {t('quality.disabled.goSettings')}
              </Link>
            </Button>
          }
        />
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        icon={Gauge}
        title={t('quality.title')}
        description={t('quality.description')}
        actions={
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setRefreshNonce((n) => n + 1)}
          >
            <RefreshCw className='mr-1.5 size-3.5' />
            {t('common.refresh')}
          </Button>
        }
      />

      <Tabs
        value={tab}
        onValueChange={(v) => setTab(v as QualityTabValue)}
        className='w-full gap-0'
      >
        <TabsList
          variant='line'
          className='h-auto w-full justify-start gap-6 bg-transparent p-0'
        >
          <TabsTrigger
            value='matrix'
            className={cn(
              'h-auto flex-none rounded-none px-0 pb-3 pt-1 text-sm font-semibold',
              'data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground',
            )}
          >
            {t('quality.tabs.matrix')}
          </TabsTrigger>
          <TabsTrigger
            value='predictor'
            className={cn(
              'h-auto flex-none rounded-none px-0 pb-3 pt-1 text-sm font-semibold',
              'data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground',
            )}
          >
            <Calculator className='mr-1.5 size-4' />
            {t('quality.tabs.predictor')}
          </TabsTrigger>
          <TabsTrigger
            value='targets'
            className={cn(
              'h-auto flex-none rounded-none px-0 pb-3 pt-1 text-sm font-semibold',
              'data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground',
            )}
          >
            <Crosshair className='mr-1.5 size-4' />
            {t('quality.tabs.targets')}
          </TabsTrigger>
          <TabsTrigger
            value='datasets'
            className={cn(
              'h-auto flex-none rounded-none px-0 pb-3 pt-1 text-sm font-semibold',
              'data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground',
            )}
          >
            <Database className='mr-1.5 size-4' />
            {t('quality.tabs.datasets')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='matrix' className='mt-6 outline-none'>
          <QualityMatrixTab refreshNonce={refreshNonce} />
        </TabsContent>

        <TabsContent value='predictor' className='mt-6 outline-none'>
          <QualityPredictorTab />
        </TabsContent>

        <TabsContent value='targets' className='mt-6 outline-none'>
          <ProbeTargetsTab refreshNonce={refreshNonce} />
        </TabsContent>

        <TabsContent value='datasets' className='mt-6 outline-none'>
          <DatasetsTab refreshNonce={refreshNonce} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  );
}
