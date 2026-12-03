'use client';

import { Suspense, useState } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, Cpu, Upload } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ConfirmDialog,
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
  computeProjectKey,
  computeQueryKey,
  type ComputeDeployment,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

import { ComputeRegionSelect } from '../components/compute-region-select';
import { DeploymentDialog } from '../components/deployment-dialog';
import { DeploymentsTab } from './tabs/deployments-tab';
import { DomainsTab } from './tabs/domains-tab';
import { MetricsTab } from './tabs/metrics-tab';
import { OverviewTab } from './tabs/overview-tab';

const sections = ['overview', 'deployments', 'domains', 'metrics'] as const;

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
  const [publish, setPublish] = useState<ComputeDeployment>();
  const [region, setRegion] = useState(0);
  const deploy = useMutation({
    mutationFn: (version: number) =>
      ComputeService.deploy(project, version, region),
    onSuccess: (updated) => {
      client.setQueryData(computeProjectKey(project.id), updated);
      void client.invalidateQueries({ queryKey: computeQueryKey });
      setPublish(undefined);
      toast.success(t('deploymentSubmitted'));
    },
    onError: () => {
      void client.invalidateQueries({
        queryKey: computeProjectKey(project.id),
      });
    },
  });
  const selectTab = (value: string) => {
    if (value === tab) return;
    router.replace(`/compute/detail?id=${project.id}&tab=${value}`, {
      scroll: false,
    });
  };
  const openDeploy = (version: ComputeDeployment) => {
    deploy.reset();
    setRegion(0);
    setPublish(version);
  };

  return (
    <>
      <PageHeader
        icon={Cpu}
        title={project.name}
        badge={
          <StatusBadge tone={project.targets?.length ? 'info' : 'neutral'}>
            {t(
              project.targets?.length ? 'deploymentConfigured' : 'unpublished',
            )}
          </StatusBadge>
        }
        actions={
          <Button
            size='sm'
            variant={tab === 'domains' ? 'outline' : 'default'}
            onClick={() => setImportOpen(true)}
          >
            <Upload data-icon='inline-start' />
            {t('import')}
          </Button>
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
          <OverviewTab project={project} />
        </TabsContent>
        <TabsContent value='deployments'>
          <DeploymentsTab project={project} onDeploy={openDeploy} />
        </TabsContent>
        <TabsContent value='domains'>
          <DomainsTab project={project} />
        </TabsContent>
        <TabsContent value='metrics'>
          <MetricsTab projectId={project.id} />
        </TabsContent>
      </Tabs>
      {importOpen && (
        <DeploymentDialog
          project={project}
          onClose={() => setImportOpen(false)}
          onImported={(version) => {
            setImportOpen(false);
            selectTab('deployments');
            if (version) openDeploy(version);
            else toast.success(t('packageImported'));
          }}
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
