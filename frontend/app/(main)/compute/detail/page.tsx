'use client';

import { Suspense, useState } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, Cpu, Play, RotateCw, Square, Upload } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  ComputeService,
  computeDeploymentsKey,
  computeProjectKey,
  computeProjectsKey,
  type ComputeProject,
  type ComputeRuntimeAction,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

import { DeploymentDialog } from '../components/deployment-dialog';
import {
  DeploymentTargetDialog,
  type DeploymentTargetEdit,
} from './components/deployment-target-dialog';
import { DeploymentsTab } from './tabs/deployments-tab';
import { DomainsTab } from './tabs/domains-tab';
import { LogsTab } from './tabs/logs-tab';
import { MetricsTab } from './tabs/metrics-tab';
import { OverviewTab } from './tabs/overview-tab';
import { SettingsTab } from './tabs/settings-tab';

const sections = [
  'overview',
  'deployments',
  'domains',
  'metrics',
  'logs',
  'settings',
] as const;

function ApplicationWorkspace({
  project,
  tab,
}: {
  project: ComputeProject;
  tab: (typeof sections)[number];
}) {
  const t = useTranslations('compute');
  const router = useRouter();
  const client = useQueryClient();
  const [importOpen, setImportOpen] = useState(false);
  const [targetEdit, setTargetEdit] = useState<DeploymentTargetEdit>();
  const lifecycle = useMutation({
    mutationFn: (action: ComputeRuntimeAction) =>
      ComputeService.changeRuntime(project, action),
    onSuccess: (updated, action) => {
      client.setQueryData(computeProjectKey(project.id), updated);
      void client.invalidateQueries({ queryKey: computeProjectsKey });
      void client.invalidateQueries({
        queryKey: computeDeploymentsKey(project.id),
      });
      toast.success(t(`runtimeActions.${action}Submitted`));
    },
    onError: (error) => {
      void client.invalidateQueries({
        queryKey: computeProjectKey(project.id),
      });
      toast.error(getErrorMessage(error, t('actionFailed')));
    },
  });
  const selectTab = (value: string) => {
    if (value === tab) return;
    router.replace(`/compute/detail?id=${project.id}&tab=${value}`, {
      scroll: false,
    });
  };
  const editTarget = (target: ComputeTarget) =>
    setTargetEdit({
      deploymentId: target.deployment_id,
      regionId: target.region_id,
    });

  return (
    <>
      <PageHeader
        icon={Cpu}
        title={project.name}
        badge={
          <StatusBadge
            tone={
              project.targets?.length && !project.stopped ? 'info' : 'neutral'
            }
          >
            {t(
              project.stopped
                ? 'stopped'
                : project.targets?.length
                  ? 'deploymentConfigured'
                  : 'unpublished',
            )}
          </StatusBadge>
        }
        actions={
          <div className='flex flex-wrap gap-2'>
            {project.targets?.length ? (
              project.stopped ? (
                <Button
                  size='sm'
                  disabled={lifecycle.isPending}
                  onClick={() => lifecycle.mutate('start')}
                >
                  <Play data-icon='inline-start' />
                  {t('runtimeActions.start')}
                </Button>
              ) : (
                <>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={lifecycle.isPending}
                    onClick={() => lifecycle.mutate('restart')}
                  >
                    <RotateCw data-icon='inline-start' />
                    {t('runtimeActions.restart')}
                  </Button>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={lifecycle.isPending}
                    onClick={() => lifecycle.mutate('stop')}
                  >
                    <Square data-icon='inline-start' />
                    {t('runtimeActions.stop')}
                  </Button>
                </>
              )
            ) : null}
            <Button
              size='sm'
              variant={
                project.stopped ||
                tab === 'logs' ||
                tab === 'domains' ||
                tab === 'settings'
                  ? 'outline'
                  : 'default'
              }
              onClick={() => setImportOpen(true)}
            >
              <Upload data-icon='inline-start' />
              {t('import')}
            </Button>
          </div>
        }
      />
      <Tabs value={tab} onValueChange={selectTab}>
        <div className='mb-3 border-b border-dashed'>
          <TabsList variant='line' className='h-auto flex-wrap justify-start'>
            {sections.map((section) => (
              <TabsTrigger key={section} value={section}>
                {t(section)}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>
        <TabsContent value='overview'>
          <OverviewTab project={project} onEditTarget={editTarget} />
        </TabsContent>
        <TabsContent value='deployments'>
          <DeploymentsTab
            project={project}
            onDeploy={(version) => setTargetEdit({ deploymentId: version.id })}
            onEditTarget={editTarget}
          />
        </TabsContent>
        <TabsContent value='domains'>
          <DomainsTab project={project} />
        </TabsContent>
        <TabsContent value='metrics'>
          <MetricsTab projectId={project.id} />
        </TabsContent>
        <TabsContent value='logs'>
          <LogsTab projectId={project.id} />
        </TabsContent>
        <TabsContent value='settings'>
          <SettingsTab project={project} onEditTarget={editTarget} />
        </TabsContent>
      </Tabs>
      {importOpen && (
        <DeploymentDialog
          project={project}
          onClose={() => setImportOpen(false)}
          onImported={(version) => {
            setImportOpen(false);
            selectTab('deployments');
            if (version) setTargetEdit({ deploymentId: version.id });
            else toast.success(t('packageImported'));
          }}
        />
      )}
      {targetEdit && (
        <DeploymentTargetDialog
          project={project}
          edit={targetEdit}
          onClose={() => setTargetEdit(undefined)}
        />
      )}
    </>
  );
}

function Detail() {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const params = useSearchParams();
  const id = Number(params.get('id'));
  const valid = Number.isSafeInteger(id) && id > 0;
  const tab =
    sections.find((section) => section === params.get('tab')) ?? 'overview';
  const query = useQuery({
    queryKey: computeProjectKey(id),
    queryFn: () => ComputeService.getProject(id),
    enabled: valid,
  });
  const project = query.data;

  return (
    <PageContainer compact className='gap-3'>
      <Button asChild variant='ghost' size='sm' className='self-start'>
        <Link href='/compute'>
          <ArrowLeft data-icon='inline-start' />
          {t('back')}
        </Link>
      </Button>
      {!valid ? (
        <EmptyStateWithBorder description={t('invalidProject')} />
      ) : query.isLoading ? (
        <LoadingStateWithBorder />
      ) : !project ? (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <ApplicationWorkspace key={project.id} project={project} tab={tab} />
      )}
    </PageContainer>
  );
}

export default function ComputeDetailPage() {
  return (
    <Suspense
      fallback={
        <PageContainer>
          <LoadingStateWithBorder />
        </PageContainer>
      }
    >
      <Detail />
    </Suspense>
  );
}
