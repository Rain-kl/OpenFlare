'use client';

import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Play, Plus } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  ConfirmDialog,
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingStateWithBorder,
  StatusBadge,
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
  ComputeService,
  computeDeploymentsKey,
  computeProjectKey,
  computeQueryKey,
  type ComputeDeployment,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { formatDateTime, getErrorMessage } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

import { useComputePages } from '../../components/compute-data';
import { ComputeRegionSelect } from '../../components/compute-region-select';
import { DeploymentDialog } from '../../components/deployment-dialog';

export function DeploymentsTab({ project }: { project: ComputeProject }) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const client = useQueryClient();
  const [importOpen, setImportOpen] = useState(false);
  const [publish, setPublish] = useState<ComputeDeployment>();
  const [region, setRegion] = useState(0);
  const query = useComputePages(
    computeDeploymentsKey(project.id),
    (before) => ComputeService.listDeployments(project.id, before),
    project.targets?.length ? 3000 : 10000,
  );
  const deploy = useMutation({
    mutationFn: (id: number) => ComputeService.deploy(project, id, region),
    onSuccess: (updated) => {
      client.setQueryData(computeProjectKey(project.id), updated);
      void client.invalidateQueries({ queryKey: computeQueryKey });
      setPublish(undefined);
    },
    onError: () => {
      void client.invalidateQueries({
        queryKey: computeProjectKey(project.id),
      });
    },
  });
  const deployments = query.data?.pages.flat() ?? [];
  const now = Math.max(query.dataUpdatedAt, 0);

  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h2 className='text-sm font-semibold'>{t('deployments')}</h2>
        <Button
          size='sm'
          onClick={() => {
            deploy.reset();
            setImportOpen(true);
          }}
        >
          <Plus data-icon='inline-start' />
          {t('import')}
        </Button>
      </div>
      {query.isError && (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      )}
      {!publish && deploy.isError && (
        <ErrorInline
          message={getErrorMessage(deploy.error, t('actionFailed'))}
        />
      )}
      {query.isLoading ? (
        <LoadingStateWithBorder />
      ) : deployments.length ? (
        <DataTableFrame
          footer={
            query.hasNextPage && (
              <Button
                variant='outline'
                size='sm'
                disabled={query.isFetchingNextPage}
                onClick={() => void query.fetchNextPage()}
              >
                {t('more')}
              </Button>
            )
          }
        >
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('version')}</TableHead>
                <TableHead>{t('source')}</TableHead>
                <TableHead>{t('state')}</TableHead>
                <TableHead>{t('servingInstances')}</TableHead>
                <TableHead>{t('created')}</TableHead>
                <TableHead className='text-center'>{t('actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {deployments.map((version) => {
                const serving =
                  version.replicas?.filter(
                    (replica) =>
                      replica.ready_until &&
                      Date.parse(replica.ready_until) > now &&
                      (replica.serving ||
                        (replica.region_id == null &&
                          project.active_deployment_id === version.id)),
                  ).length ?? 0;
                const deployed = project.targets?.some(
                  (target) => target.deployment_id === version.id,
                );
                const state = version.package_retired
                  ? 'packageRetired'
                  : serving > 0
                    ? 'active'
                    : deployed
                      ? 'rollingDeployment'
                      : 'stored';
                return (
                  <TableRow key={version.id}>
                    <TableCell>
                      <div className='font-mono'>#{version.id}</div>
                      <div
                        title={version.package_sha256}
                        className='text-xs text-muted-foreground'
                      >
                        {version.package_sha256.slice(0, 12)} ·{' '}
                        {formatBytes(version.package_size)}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div>{t(version.source || 'upload')}</div>
                      <div
                        className='max-w-56 truncate text-xs text-muted-foreground'
                        title={version.source_ref}
                      >
                        {version.source_ref}
                      </div>
                    </TableCell>
                    <TableCell>
                      <StatusBadge
                        tone={
                          serving > 0
                            ? 'success'
                            : deployed
                              ? 'info'
                              : 'neutral'
                        }
                      >
                        {t(state)}
                      </StatusBadge>
                    </TableCell>
                    <TableCell className='tabular-nums'>{serving}</TableCell>
                    <TableCell>{formatDateTime(version.created_at)}</TableCell>
                    <TableCell>
                      <ListActions>
                        <ListActionButton
                          icon={Play}
                          label={t('deployPackage')}
                          disabled={deploy.isPending || version.package_retired}
                          loading={
                            deploy.isPending && deploy.variables === version.id
                          }
                          onClick={() => {
                            deploy.reset();
                            setRegion(0);
                            setPublish(version);
                          }}
                        />
                      </ListActions>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </DataTableFrame>
      ) : (
        !query.isError && (
          <EmptyStateWithBorder description={t('emptyDeployments')} />
        )
      )}
      {importOpen && (
        <DeploymentDialog
          project={project}
          onClose={() => setImportOpen(false)}
        />
      )}
      {publish && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !deploy.isPending) setPublish(undefined);
          }}
          title={t('deployPackage')}
          description={t('deployPackageDescription', { version: publish.id })}
          tone='default'
          confirmLabel={t('deployPackage')}
          loading={deploy.isPending}
          onConfirm={() => deploy.mutate(publish.id)}
        >
          <ComputeRegionSelect
            id='compute-deploy-region'
            region={region}
            onChange={setRegion}
            disabled={deploy.isPending}
          />
          {deploy.isError && (
            <ErrorInline
              message={getErrorMessage(deploy.error, t('actionFailed'))}
            />
          )}
        </ConfirmDialog>
      )}
    </div>
  );
}
