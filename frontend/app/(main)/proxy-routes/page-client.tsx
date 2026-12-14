'use client';

import { useRouter } from 'next/navigation';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Plus,
  RefreshCw,
  Route,
  SlidersHorizontal,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  EmptyStateWithBorder,
  ListActionButton,
  ListActions,
  PageContainer,
  PageHeader,
  SearchInput,
  Sensitive,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type { ProxyRouteItem } from '@/lib/services/openflare';
import { ProxyRouteService } from '@/lib/services/openflare';

import { useTranslations } from 'next-intl';

import {
  getRouteDomainNames,
  getRouteDomainsLabel,
  getRoutePrimaryDomain,
  getUpstreamSummary,
  isSensitiveUpstreamRoute,
} from './components/helpers';
import { ProxyRouteCreateSheet } from './components/proxy-route-create-sheet';

export function ProxyRoutesPageClient() {
  const t = useTranslations('proxyRoutes');
  const tc = useTranslations('common');
  const router = useRouter();
  const [routes, setRoutes] = useState<ProxyRouteItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [keyword, setKeyword] = useState('');
  const [isCreateOpen, setIsCreateOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<ProxyRouteItem | null>(null);
  const [deleting, setDeleting] = useState(false);

  const fetchRoutes = useCallback(async () => {
    setLoading(true);
    try {
      const data = await ProxyRouteService.list();
      setRoutes(data);
    } catch (error) {
      toast.error(t('loadListFailed'), {
        description: error instanceof Error ? error.message : t('unknownError'),
      });
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void fetchRoutes();
  }, [fetchRoutes]);

  const filteredRoutes = useMemo(() => {
    const normalizedKeyword = keyword.trim().toLowerCase();
    if (!normalizedKeyword) {
      return routes;
    }

    return routes.filter((route) => {
      const haystack = [
        route.site_name,
        getRoutePrimaryDomain(route),
        ...getRouteDomainNames(route),
        route.origin_url,
      ]
        .join(' ')
        .toLowerCase();

      return haystack.includes(normalizedKeyword);
    });
  }, [keyword, routes]);

  const handleDelete = async () => {
    if (!deleteTarget) {
      return;
    }

    setDeleting(true);
    try {
      await ProxyRouteService.deleteById(deleteTarget.id);
      toast.success(t('siteDeleted'));
      setDeleteTarget(null);
      await fetchRoutes();
    } catch (error) {
      toast.error(t('deleteFailed'), {
        description: error instanceof Error ? error.message : t('unknownError'),
      });
    } finally {
      setDeleting(false);
    }
  };

  return (
    <PageContainer>
      <PageHeader
        icon={Route}
        title={t('title')}
        actions={
          <>
            <Button
              size='sm'
              variant='secondary'
              className='h-8 gap-1.5 text-xs'
              onClick={() => void fetchRoutes()}
              disabled={loading}
            >
              <RefreshCw
                className={`size-3 ${loading ? 'animate-spin' : ''}`}
              />
              {t('refresh')}
            </Button>
            <Button
              size='sm'
              className='h-8 gap-1.5 text-xs'
              onClick={() => setIsCreateOpen(true)}
            >
              <Plus className='size-3.5' />
              {t('createRule')}
            </Button>
          </>
        }
      />

      <Card>
        <CardHeader className='pb-3'>
          <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
            <CardTitle className='text-sm font-semibold'>
              {t('listTitle')}
            </CardTitle>
            <SearchInput
              value={keyword}
              onValueChange={setKeyword}
              placeholder={t('searchPlaceholder')}
              containerClassName='sm:w-72'
              className='h-8 text-xs'
            />
          </div>
        </CardHeader>
        <CardContent>
          {loading ? (
            <div className='space-y-2'>
              {Array.from({ length: 5 }).map((_, index) => (
                <Skeleton key={index} className='h-10 w-full' />
              ))}
            </div>
          ) : filteredRoutes.length === 0 ? (
            <EmptyStateWithBorder
              icon={Route}
              title={routes.length === 0 ? t('emptyTitle') : t('noMatches')}
              description={
                routes.length === 0 ? t('emptyDesc') : t('noMatchesDesc')
              }
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('siteName')}</TableHead>
                  <TableHead>{t('domain')}</TableHead>
                  <TableHead>{t('status')}</TableHead>
                  <TableHead>{t('upstream')}</TableHead>
                  <TableHead className='text-center'>{t('actions')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredRoutes.map((route) => (
                  <TableRow key={route.id}>
                    <TableCell className='font-medium'>
                      {route.site_name}
                    </TableCell>
                    <TableCell
                      className='max-w-[220px] truncate'
                      title={getRouteDomainsLabel(route, t)}
                    >
                      {getRoutePrimaryDomain(route) ||
                        getRouteDomainsLabel(route, t)}
                    </TableCell>
                    <TableCell>
                      <Badge variant={route.enabled ? 'default' : 'secondary'}>
                        {route.enabled ? t('enabled') : t('disabled')}
                      </Badge>
                    </TableCell>
                    <TableCell className='max-w-[280px] truncate'>
                      {isSensitiveUpstreamRoute(route) ? (
                        <Sensitive title={getUpstreamSummary(route, t)}>
                          {getUpstreamSummary(route, t)}
                        </Sensitive>
                      ) : (
                        getUpstreamSummary(route, t)
                      )}
                    </TableCell>
                    <TableCell className='text-center'>
                      <ListActions>
                        <ListActionButton
                          icon={SlidersHorizontal}
                          label={t('configure')}
                          href={`/proxy-routes/detail?id=${route.id}`}
                        />
                        <ListActionButton
                          icon={Trash2}
                          label={tc('delete')}
                          tone='destructive'
                          onClick={() => setDeleteTarget(route)}
                        />
                      </ListActions>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <ProxyRouteCreateSheet
        open={isCreateOpen}
        onOpenChange={setIsCreateOpen}
        onCreated={(route) => {
          toast.success(t('siteCreated'));
          void fetchRoutes();
          router.push(`/proxy-routes/detail?id=${route.id}&section=domains`);
        }}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) {
            setDeleteTarget(null);
          }
        }}
        title={t('deleteSiteTitle')}
        description={
          deleteTarget
            ? t('deleteSiteDesc', { name: deleteTarget.site_name })
            : undefined
        }
        confirmLabel={deleting ? t('deleting') : tc('delete')}
        cancelLabel={tc('cancel')}
        loading={deleting}
        onConfirm={handleDelete}
      />
    </PageContainer>
  );
}
