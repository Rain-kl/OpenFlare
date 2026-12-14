'use client';

import { useMemo, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Eye, Plus, Trash2 } from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  DataTableFrame,
  EmptyStateWithBorder,
  ListActionButton,
  ListActions,
  Sensitive,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  ZoneDomainService,
  zoneQueryKey,
  type ProxyRouteItem,
  type TlsCertificateItem,
  type ZoneDomainItem,
} from '@/lib/services/openflare';

import { useTranslations } from 'next-intl';

import {
  getUpstreamLabels,
  isSensitiveUpstreamRoute,
} from '../../../proxy-routes/components/helpers';
import { ZoneDomainDialog } from './zone-domain-dialog';

export function ZoneDomainsTable({
  zoneId,
  zoneRoot,
  domains,
  certificates,
  routes,
  routesLoading = false,
  onChanged,
}: {
  zoneId: number;
  zoneRoot: string;
  domains: ZoneDomainItem[];
  certificates: TlsCertificateItem[];
  routes: ProxyRouteItem[];
  routesLoading?: boolean;
  onChanged(): Promise<unknown> | void;
}) {
  const t = useTranslations('websites');
  const tc = useTranslations('common');
  const tp = useTranslations('proxyRoutes');
  const queryClient = useQueryClient();
  const [createOpen, setCreateOpen] = useState(false);
  const [cleanupOpen, setCleanupOpen] = useState(false);
  const [deleting, setDeleting] = useState<ZoneDomainItem | null>(null);

  const unlinkedCount = useMemo(
    () => domains.filter((domain) => !domain.proxy_route_id).length,
    [domains],
  );

  const refreshZoneQueries = async () => {
    await Promise.all([
      onChanged(),
      queryClient.invalidateQueries({ queryKey: zoneQueryKey }),
    ]);
  };

  const remove = useMutation({
    mutationFn: (id: number) => ZoneDomainService.deleteById(zoneId, id),
    onSuccess: async () => {
      toast.success(t('domainDeleted'));
      setDeleting(null);
      await refreshZoneQueries();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t('deleteFailed')),
  });

  const cleanupUnlinked = useMutation({
    mutationFn: () => ZoneDomainService.cleanupUnlinked(zoneId),
    onSuccess: async (result) => {
      toast.success(
        result.deleted_count > 0
          ? t('unlinkedDomainsCleaned', { count: result.deleted_count })
          : t('noUnlinkedDomains'),
      );
      setCleanupOpen(false);
      await refreshZoneQueries();
    },
    onError: (error) =>
      toast.error(
        error instanceof Error ? error.message : t('cleanupUnlinkedFailed'),
      ),
  });

  const certificateMap = useMemo(
    () =>
      new Map(certificates.map((certificate) => [certificate.id, certificate])),
    [certificates],
  );
  const routeMap = useMemo(
    () => new Map(routes.map((route) => [route.id, route])),
    [routes],
  );

  return (
    <>
      <div className='mb-3 flex flex-wrap items-center justify-end gap-2'>
        <Button
          variant='outline'
          size='sm'
          className='h-7 text-xs'
          disabled={unlinkedCount === 0 || cleanupUnlinked.isPending}
          onClick={() => setCleanupOpen(true)}
        >
          <Trash2 className='mr-1 size-3.5' />
          {unlinkedCount > 0
            ? t('cleanupUnlinkedCount', { count: unlinkedCount })
            : t('cleanupUnlinked')}
        </Button>
        <Button
          variant='secondary'
          size='sm'
          className='h-7 text-xs'
          onClick={() => setCreateOpen(true)}
        >
          <Plus className='mr-1 size-3.5' />
          {t('addDomain')}
        </Button>
      </div>

      {domains.length === 0 ? (
        <EmptyStateWithBorder description={t('emptyDomains')} />
      ) : (
        <DataTableFrame>
          <Table className='w-full min-w-full caption-bottom text-sm'>
            <TableHeader className='sticky top-0 z-20 bg-background'>
              <TableRow className='border-b border-dashed hover:bg-transparent'>
                <TableHead className='h-8 whitespace-nowrap py-2 min-w-[160px]'>
                  FQDN
                </TableHead>
                <TableHead className='h-8 whitespace-nowrap py-2 min-w-[120px]'>
                  {t('certificate')}
                </TableHead>
                <TableHead className='h-8 whitespace-nowrap py-2 min-w-[200px]'>
                  {t('upstream')}
                </TableHead>
                <TableHead className='sticky right-0 z-10 h-8 w-[90px] bg-background py-2 text-center'>
                  {t('actions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {domains.map((domain) => {
                const route =
                  domain.proxy_route_id != null
                    ? routeMap.get(domain.proxy_route_id)
                    : undefined;
                const upstreams = route ? getUpstreamLabels(route, tp) : [];
                const certLabel = domain.cert_id
                  ? (certificateMap.get(domain.cert_id)?.name ??
                    t('certNumber', { id: domain.cert_id }))
                  : t('unbound');

                return (
                  <TableRow
                    key={domain.id}
                    className='group border-dashed hover:bg-muted/30'
                  >
                    <TableCell className='py-1'>
                      <span
                        className='max-w-[220px] truncate text-[11px] font-medium leading-tight'
                        title={domain.domain}
                      >
                        {domain.domain}
                      </span>
                    </TableCell>
                    <TableCell className='py-1 font-mono text-[10px] whitespace-nowrap text-muted-foreground'>
                      {certLabel}
                    </TableCell>
                    <TableCell className='max-w-[280px] py-1'>
                      {!domain.proxy_route_id ? (
                        <span className='font-mono text-[10px] text-muted-foreground'>
                          {t('unlinkedRoute')}
                        </span>
                      ) : routesLoading && !route ? (
                        <span className='font-mono text-[10px] text-muted-foreground'>
                          {t('loadingEllipsis')}
                        </span>
                      ) : upstreams.length === 0 ? (
                        <span className='font-mono text-[10px] text-muted-foreground'>
                          {t('upstreamUnset')}
                        </span>
                      ) : (
                        <div className='flex flex-col gap-0'>
                          {upstreams.map((upstream) =>
                            route && isSensitiveUpstreamRoute(route) ? (
                              <Sensitive
                                key={upstream}
                                className='truncate font-mono text-[10px] leading-tight text-muted-foreground'
                                title={upstream}
                              >
                                {upstream}
                              </Sensitive>
                            ) : (
                              <span
                                key={upstream}
                                className='truncate font-mono text-[10px] leading-tight text-muted-foreground'
                                title={upstream}
                              >
                                {upstream}
                              </span>
                            ),
                          )}
                        </div>
                      )}
                    </TableCell>
                    <TableCell
                      className='sticky right-0 z-10 bg-background py-1 text-center'
                      onClick={(event) => event.stopPropagation()}
                    >
                      <ListActions>
                        {domain.proxy_route_id ? (
                          <ListActionButton
                            icon={Eye}
                            label={t('viewRoute')}
                            href={`/proxy-routes/detail?id=${domain.proxy_route_id}`}
                          />
                        ) : null}
                        <ListActionButton
                          icon={Trash2}
                          label={t('deleteDomain')}
                          tone='destructive'
                          onClick={() => setDeleting(domain)}
                        />
                      </ListActions>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </DataTableFrame>
      )}

      <ZoneDomainDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        zoneId={zoneId}
        zoneRoot={zoneRoot}
        onSaved={onChanged}
      />

      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) {
            setDeleting(null);
          }
        }}
        title={t('deleteDomainTitle')}
        description={t('deleteDomainDesc', { domain: deleting?.domain ?? '' })}
        confirmLabel={remove.isPending ? t('deleting') : t('confirmDelete')}
        cancelLabel={tc('cancel')}
        loading={remove.isPending}
        disabled={!deleting}
        onConfirm={() => {
          if (deleting) {
            remove.mutate(deleting.id);
          }
        }}
      />

      <ConfirmDialog
        open={cleanupOpen}
        onOpenChange={(open) => {
          if (!cleanupUnlinked.isPending) {
            setCleanupOpen(open);
          }
        }}
        title={t('cleanupUnlinkedTitle')}
        description={t('cleanupUnlinkedDesc', { count: unlinkedCount })}
        confirmLabel={
          cleanupUnlinked.isPending
            ? t('cleaningUnlinked')
            : t('confirmCleanupUnlinked')
        }
        cancelLabel={tc('cancel')}
        tone='default'
        loading={cleanupUnlinked.isPending}
        disabled={unlinkedCount === 0}
        onConfirm={() => cleanupUnlinked.mutate()}
      />
    </>
  );
}
