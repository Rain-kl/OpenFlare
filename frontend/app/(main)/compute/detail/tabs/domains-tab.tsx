'use client';

import { useState } from 'react';
import Link from 'next/link';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ExternalLink, Plus } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Field, FieldLabel } from '@/components/ui/field';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { ProxyRouteService } from '@/lib/services/openflare';
import type { ComputeProject } from '@/lib/services/openflare/compute';
import { listAllZoneDomains } from '@/lib/services/openflare/zone.service';
import { getErrorMessage } from '@/lib/utils';

import { ComputeRegionSelect } from '../../components/compute-region-select';

export const siteRoutesKey = ['openflare', 'proxy-routes'] as const;

export function useComputeRoutes(projectId: number) {
  const query = useQuery({
    queryKey: siteRoutesKey,
    queryFn: () => ProxyRouteService.list(),
  });
  return {
    query,
    routes:
      query.data?.filter((route) => route.compute_project_id === projectId) ??
      [],
  };
}

export function DomainsTab({ project }: { project: ComputeProject }) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [domainId, setDomainId] = useState('');
  const [region, setRegion] = useState(0);
  const { query, routes } = useComputeRoutes(project.id);
  const domains = useQuery({
    queryKey: ['openflare', 'zone-domains'],
    queryFn: listAllZoneDomains,
    enabled: open,
  });
  const options =
    domains.data?.filter((domain) => !domain.proxy_route_id) ?? [];
  const binding = useMutation({
    mutationFn: () => {
      const domain = options.find((item) => String(item.id) === domainId);
      if (!domain) throw new Error(t('selectDomain'));
      const https = domain.cert_id != null && domain.cert_id > 0;
      return ProxyRouteService.create({
        site_name: domain.domain,
        zone_domain_ids: [domain.id],
        origin_id: null,
        origin_url: '',
        origin_scheme: 'http',
        origin_address: '',
        origin_port: '',
        origin_uri: '',
        origin_host: '',
        upstreams: [],
        enabled: true,
        enable_https: https,
        redirect_http: https,
        cache_enabled: false,
        cache_policy: '',
        cache_rules: [],
        custom_headers: [],
        basic_auth_enabled: false,
        upstream_type: 'compute',
        compute_project_id: project.id,
        compute_region_id: region,
      });
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: siteRoutesKey });
      void client.invalidateQueries({
        queryKey: ['openflare', 'zone-domains'],
      });
      setOpen(false);
    },
  });

  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h2 className='text-sm font-semibold'>{t('domains')}</h2>
        <Button
          size='sm'
          onClick={() => {
            setDomainId('');
            setRegion(0);
            binding.reset();
            setOpen(true);
          }}
        >
          <Plus data-icon='inline-start' />
          {t('bindDomain')}
        </Button>
      </div>
      {query.isError && (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isPending ? (
        <LoadingStateWithBorder />
      ) : routes.length ? (
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('domain')}</TableHead>
                <TableHead>{t('site')}</TableHead>
                <TableHead className='text-center'>{t('actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {routes.flatMap((route) =>
                (route.zone_domains.length ? route.zone_domains : [null]).map(
                  (domain) => (
                    <TableRow key={`${route.id}:${domain?.id ?? 0}`}>
                      <TableCell className='break-all'>
                        {domain?.domain ?? '—'}
                      </TableCell>
                      <TableCell>
                        <Link
                          className='hover:underline'
                          href={`/proxy-routes/detail?id=${route.id}`}
                        >
                          {route.site_name}
                        </Link>
                      </TableCell>
                      <TableCell>
                        <ListActions>
                          {domain &&
                            route.enabled &&
                            project.targets?.some(
                              (target) =>
                                target.region_id ===
                                (route.compute_region_id ?? 0),
                            ) &&
                            !domain.domain.startsWith('*.') && (
                              <ListActionButton
                                icon={ExternalLink}
                                label={t('visit')}
                                href={`${route.enable_https ? 'https' : 'http'}://${domain.domain}`}
                                external
                              />
                            )}
                        </ListActions>
                      </TableCell>
                    </TableRow>
                  ),
                ),
              )}
            </TableBody>
          </Table>
        </DataTableFrame>
      ) : (
        !query.isError && (
          <EmptyStateWithBorder description={t('emptyDomains')} />
        )
      )}
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!binding.isPending) setOpen(next);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('bindDomain')}</DialogTitle>
            <DialogDescription>{t('bindDescription')}</DialogDescription>
          </DialogHeader>
          <form
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault();
              binding.mutate();
            }}
          >
            <Field>
              <FieldLabel htmlFor='compute-domain'>{t('domain')}</FieldLabel>
              <select
                id='compute-domain'
                value={domainId}
                onChange={(event) => setDomainId(event.target.value)}
                disabled={binding.isPending || domains.isPending}
                required
                className='h-9 rounded-md border bg-background px-2 text-sm'
              >
                <option value='' disabled>
                  {t('selectDomain')}
                </option>
                {options.map((domain) => (
                  <option key={domain.id} value={domain.id}>
                    {domain.domain}
                  </option>
                ))}
              </select>
            </Field>
            <ComputeRegionSelect
              id='compute-domain-region'
              region={region}
              onChange={setRegion}
              disabled={binding.isPending}
            />
            {domains.isPending && (
              <p className='text-sm text-muted-foreground'>
                {common('loading')}
              </p>
            )}
            {domains.isError && (
              <ErrorInline
                message={getErrorMessage(domains.error, common('loadFailed'))}
                onRetry={() => void domains.refetch()}
              />
            )}
            {domains.isSuccess && !options.length && (
              <p className='text-sm text-muted-foreground'>
                {t('noFreeDomains')}{' '}
                <Link href='/websites' className='underline'>
                  {t('manageDomains')}
                </Link>
              </p>
            )}
            {binding.isError && (
              <ErrorInline
                message={getErrorMessage(binding.error, t('actionFailed'))}
              />
            )}
            <DialogFooter>
              <Button
                type='button'
                variant='outline'
                onClick={() => setOpen(false)}
                disabled={binding.isPending}
              >
                {common('cancel')}
              </Button>
              <Button type='submit' disabled={!domainId || binding.isPending}>
                {t('bindDomain')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
