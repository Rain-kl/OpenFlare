'use client';

import { Play } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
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
  type ComputeDeployment,
  type ComputeProject,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';
import { formatDateTime, getErrorMessage } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

import { useComputePages } from '../../components/compute-data';
import { DeploymentTargets } from '../components/deployment-targets';

export function DeploymentsTab({
  project,
  onDeploy,
  onEditTarget,
}: {
  project: ComputeProject;
  onDeploy: (version: ComputeDeployment) => void;
  onEditTarget: (target: ComputeTarget) => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const query = useComputePages(
    computeDeploymentsKey(project.id),
    (before) => ComputeService.listDeployments(project.id, before),
    project.targets?.length ? 3000 : 10000,
  );
  const deployments = query.data?.pages.flat() ?? [];
  const now = Math.max(query.dataUpdatedAt, 0);

  return (
    <div className='flex flex-col gap-5'>
      <DeploymentTargets project={project} onEditTarget={onEditTarget} />
      <section
        aria-labelledby='deployment-history'
        className='flex flex-col gap-2'
      >
        <h2 id='deployment-history' className='text-sm font-semibold'>
          {t('deploymentHistory')}
        </h2>
        {query.isError && (
          <ErrorInline
            message={getErrorMessage(query.error, common('loadFailed'))}
            onRetry={() => void query.refetch()}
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
                        replica.serving &&
                        replica.ready_until &&
                        Date.parse(replica.ready_until) > now,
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
                    <TableRow
                      key={version.id}
                      className={deployed ? 'bg-muted/35' : undefined}
                    >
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
                      <TableCell>
                        {formatDateTime(version.created_at)}
                      </TableCell>
                      <TableCell>
                        <ListActions>
                          <ListActionButton
                            icon={Play}
                            label={t('deployPackage')}
                            disabled={version.package_retired}
                            onClick={() => onDeploy(version)}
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
      </section>
    </div>
  );
}
