'use client';

import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, Globe, Pencil, Trash2 } from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  ProxyRouteService,
  TlsCertificateService,
  ZoneService,
  zoneQueryKey,
} from '@/lib/services/openflare';
import { useTranslations } from 'next-intl';

import { getErrorMessage } from '../components/website-utils';
import { ZoneCertificatesPanel } from './components/zone-certificates';
import { ZoneDomainsTable } from './components/zone-domains-table';
import { ZoneEditorDialog } from './components/zone-editor-dialog';
import { ZoneOverviewPanel } from './components/zone-overview';

const zoneTabs = ['overview', 'domains', 'certificates', 'settings'] as const;
export type ZonePageTab = (typeof zoneTabs)[number];

function getZonePageTab(value: string | null | undefined): ZonePageTab {
  return zoneTabs.includes(value as ZonePageTab)
    ? (value as ZonePageTab)
    : 'overview';
}

function getZoneIdFromPathname(pathname: string | null): number {
  const match = pathname?.match(/^\/websites\/([^/]+)$/);
  return Number(match?.[1]);
}

export function ZonePageClient() {
  const t = useTranslations('websites');
  const tc = useTranslations('common');
  const [mounted, setMounted] = useState(false);
  useEffect(() => {
    setMounted(true);
  }, []);

  const router = useRouter();
  const pathname = usePathname();
  const zoneId = useMemo(() => getZoneIdFromPathname(pathname), [pathname]);
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const activeTab = useMemo(
    () => getZonePageTab(searchParams.get('tab')),
    [searchParams],
  );
  const [editZone, setEditZone] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const setActiveTab = useCallback(
    (tab: string) => {
      const next = getZonePageTab(tab);
      const params = new URLSearchParams(searchParams.toString());
      if (next === 'overview') {
        params.delete('tab');
      } else {
        params.set('tab', next);
      }
      const query = params.toString();
      router.replace(query ? `${pathname}?${query}` : pathname, {
        scroll: false,
      });
    },
    [pathname, router, searchParams],
  );

  const overviewQuery = useQuery({
    queryKey: [...zoneQueryKey, zoneId],
    queryFn: () => ZoneService.getOverview(zoneId),
    enabled: Number.isInteger(zoneId) && zoneId > 0,
  });

  const certificatesQuery = useQuery({
    queryKey: ['openflare', 'tls-certificates'],
    queryFn: () => TlsCertificateService.list(),
    enabled: overviewQuery.isSuccess,
  });

  const routesQuery = useQuery({
    queryKey: ['openflare', 'proxy-routes'],
    queryFn: () => ProxyRouteService.list(),
    enabled: overviewQuery.isSuccess,
  });

  const deleteZone = useMutation({
    mutationFn: () => ZoneService.deleteById(zoneId),
    onSuccess: async () => {
      toast.success(t('zoneDeleted'));
      await queryClient.invalidateQueries({ queryKey: zoneQueryKey });
      router.replace('/websites');
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  if (!mounted) {
    return (
      <PageContainer>
        <LoadingStateWithBorder icon={Globe} description={t('loadingDetail')} />
      </PageContainer>
    );
  }

  if (!Number.isInteger(zoneId) || zoneId <= 0) {
    return (
      <PageContainer>
        <EmptyStateWithBorder icon={Globe} description={t('invalidId')} />
      </PageContainer>
    );
  }

  if (overviewQuery.isLoading) {
    return (
      <PageContainer>
        <LoadingStateWithBorder icon={Globe} description={t('loadingDetail')} />
      </PageContainer>
    );
  }

  if (overviewQuery.isError || !overviewQuery.data) {
    return (
      <PageContainer className='gap-4'>
        <Button
          variant='ghost'
          size='sm'
          className='h-8 w-fit gap-1.5 px-0 text-xs'
          onClick={() => router.back()}
        >
          <ArrowLeft className='size-3.5' />
          {t('back')}
        </Button>
        <EmptyStateWithBorder icon={Globe} description={t('notFound')} />
      </PageContainer>
    );
  }

  const overview = overviewQuery.data;
  const certificates = certificatesQuery.data ?? [];
  const routes = routesQuery.data ?? [];
  const boundCertCount = new Set(
    overview.domains
      .map((domain) => domain.cert_id)
      .filter((id): id is number => id != null),
  ).size;

  return (
    <PageContainer>
      <div className='space-y-4'>
        <Button
          variant='ghost'
          size='sm'
          className='h-8 gap-1.5 px-0 text-xs'
          onClick={() => router.back()}
        >
          <ArrowLeft className='size-3.5' />
          {t('back')}
        </Button>

        <PageHeader
          icon={Globe}
          title={overview.zone.domain}
          description={t('detailSubtitle')}
        />
      </div>

      <Tabs value={activeTab} onValueChange={setActiveTab} className='w-full'>
        <TabsList variant='line' className='mb-6 inline-flex w-fit gap-8'>
          <TabsTrigger
            value='overview'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('tabOverview')}
          </TabsTrigger>
          <TabsTrigger
            value='domains'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('tabDomains', { count: overview.domains.length })}
          </TabsTrigger>
          <TabsTrigger
            value='certificates'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {t('tabCertificates', { count: boundCertCount })}
          </TabsTrigger>
          <TabsTrigger
            value='settings'
            className='px-0 pb-2 text-xs font-semibold'
          >
            {tc('settings')}
          </TabsTrigger>
        </TabsList>

        <TabsContent value='overview'>
          <ZoneOverviewPanel overview={overview} zoneId={zoneId} />
        </TabsContent>
        <TabsContent value='domains'>
          <ZoneDomainsTable
            zoneId={zoneId}
            zoneRoot={overview.zone.domain}
            domains={overview.domains}
            certificates={certificates}
            routes={routes}
            routesLoading={routesQuery.isLoading}
            onChanged={() => overviewQuery.refetch()}
          />
        </TabsContent>
        <TabsContent value='certificates'>
          <ZoneCertificatesPanel
            domains={overview.domains}
            certificates={certificates}
          />
        </TabsContent>
        <TabsContent value='settings'>
          <div className='space-y-4'>
            <div className='rounded-lg border border-dashed p-4'>
              <p className='text-sm font-semibold'>{t('basicInfo')}</p>
              <p className='mt-1 text-sm text-muted-foreground'>
                {t('basicInfoDesc')}
              </p>
              <div className='mt-3 grid gap-2 text-sm sm:grid-cols-2'>
                <div>
                  <p className='text-xs text-muted-foreground'>
                    {t('currentRoot')}
                  </p>
                  <p className='mt-1 font-mono text-[13px] font-medium'>
                    {overview.zone.domain}
                  </p>
                </div>
                <div>
                  <p className='text-xs text-muted-foreground'>
                    {t('domainCount')}
                  </p>
                  <p className='mt-1 font-mono text-[13px] font-medium'>
                    {overview.domains.length}
                  </p>
                </div>
              </div>
              <Button
                variant='outline'
                size='sm'
                className='mt-4 h-7 text-xs'
                onClick={() => setEditZone(true)}
              >
                <Pencil className='mr-1 size-3.5' />
                {t('editRoot')}
              </Button>
            </div>

            <div className='rounded-lg border border-dashed border-destructive/30 p-4'>
              <p className='text-sm font-semibold text-destructive'>
                {t('dangerZone')}
              </p>
              <p className='mt-1 text-sm text-muted-foreground'>
                {t('dangerZoneDesc')}
              </p>
              <Button
                variant='destructive'
                size='sm'
                className='mt-4 h-7 text-xs'
                onClick={() => setConfirmDelete(true)}
              >
                <Trash2 className='mr-1 size-3.5' />
                {t('deleteZone')}
              </Button>
            </div>
          </div>
        </TabsContent>
      </Tabs>

      <ZoneEditorDialog
        open={editZone}
        onOpenChange={setEditZone}
        zone={overview.zone}
      />

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t('deleteZoneTitle')}
        description={t('deleteZoneDesc', { domain: overview.zone.domain })}
        confirmLabel={deleteZone.isPending ? t('deleting') : t('confirmDelete')}
        loading={deleteZone.isPending}
        onConfirm={() => deleteZone.mutate()}
      />
    </PageContainer>
  );
}
