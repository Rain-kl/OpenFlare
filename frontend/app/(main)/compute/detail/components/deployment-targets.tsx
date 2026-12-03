import { useQuery } from '@tanstack/react-query';
import { Settings2 } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  ListActionButton,
  ListActions,
} from '@/components/common';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { NodeTagService, nodeTagQueryKey } from '@/lib/services/openflare';
import type {
  ComputeProject,
  ComputeTarget,
} from '@/lib/services/openflare/compute';

export function DeploymentTargets({
  project,
  onEditTarget,
}: {
  project: ComputeProject;
  onEditTarget: (target: ComputeTarget) => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const targets = project.targets ?? [];
  const tags = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
    enabled: targets.some((target) => target.region_id !== 0),
  });

  return (
    <section
      aria-labelledby='deployment-targets'
      className='flex flex-col gap-2'
    >
      <h2
        id='deployment-targets'
        className='scroll-mt-20 text-sm font-semibold'
      >
        {t('currentDeploymentTargets')}
      </h2>
      {tags.isError && (
        <ErrorInline
          message={common('loadFailed')}
          onRetry={() => void tags.refetch()}
        />
      )}
      {targets.length ? (
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('executionRegion')}</TableHead>
                <TableHead>{t('version')}</TableHead>
                <TableHead>{t('executor')}</TableHead>
                <TableHead className='text-center'>{t('actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {targets.map((target) => {
                const count = target.executor_nodes?.length ?? 0;
                return (
                  <TableRow key={target.region_id}>
                    <TableCell className='max-w-56 font-medium whitespace-normal wrap-anywhere'>
                      {target.region_id === 0
                        ? t('mainRegion')
                        : (tags.data?.find((tag) => tag.id === target.region_id)
                            ?.name ?? `#${target.region_id}`)}
                    </TableCell>
                    <TableCell className='font-mono'>
                      #{target.deployment_id}
                    </TableCell>
                    <TableCell>
                      {count
                        ? t('selectedExecutorsCount', { count })
                        : t('allRegionExecutors')}
                    </TableCell>
                    <TableCell>
                      <ListActions>
                        <ListActionButton
                          icon={Settings2}
                          label={t('deploymentTargetSettings')}
                          onClick={() => onEditTarget(target)}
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
        <EmptyStateWithBorder compact description={t('noDeploymentTargets')} />
      )}
    </section>
  );
}
