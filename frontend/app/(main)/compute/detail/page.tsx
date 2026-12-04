'use client';

import { Suspense, useState } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  ArrowLeft,
  Check,
  Copy,
  Cpu,
  ExternalLink,
  Globe,
  Layers,
  LayoutGrid,
  Play,
  RotateCw,
  ScrollText,
  Settings2,
  Square,
  Upload,
} from 'lucide-react';
import { useFormatter, useNow, useTranslations } from 'next-intl';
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
import { Spinner } from '@/components/ui/spinner';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  ComputeService,
  computeDeploymentsKey,
  computeProjectKey,
  computeProjectsKey,
  type ComputeProject,
  type ComputeRuntimeAction,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';
import { copyTextToClipboard, getErrorMessage } from '@/lib/utils';

import { DeploymentDialog } from '../components/deployment-dialog';
import {
  DeploymentTargetDialog,
  type DeploymentTargetEdit,
} from './components/deployment-target-dialog';
import { useComputeFleet } from './components/use-compute-fleet';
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

export type ComputeDetailTab = (typeof sections)[number];

const SECTION_ICONS = {
  overview: LayoutGrid,
  deployments: Layers,
  domains: Globe,
  metrics: Activity,
  logs: ScrollText,
  settings: Settings2,
} as const;

function ApplicationWorkspace({
  project,
  tab,
}: {
  project: ComputeProject;
  tab: ComputeDetailTab;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const format = useFormatter();
  const now = useNow({ updateInterval: 60000 });
  const router = useRouter();
  const client = useQueryClient();
  const [importOpen, setImportOpen] = useState(false);
  const [targetEdit, setTargetEdit] = useState<DeploymentTargetEdit>();
  const [copiedUrl, setCopiedUrl] = useState(false);

  const fleet = useComputeFleet(project, {
    poll: tab === 'overview',
  });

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

  const pendingAction = lifecycle.isPending ? lifecycle.variables : undefined;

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

  const primaryEndpoint =
    fleet.endpoints.find((item) => item.routable && item.url) ??
    fleet.endpoints.find((item) => item.url);
  const targetVersions = [
    ...new Set(fleet.targets.map((target) => target.deployment_id)),
  ];
  const updatedAt = new Date(project.updated_at);
  const liveBadgeLabel =
    fleet.liveState.key === 'healthy'
      ? t('overviewMetrics.running')
      : fleet.liveState.key === 'rolling'
        ? t('rollingDeployment')
        : fleet.liveState.key === 'degraded'
          ? t('overviewMetrics.waitingReady')
          : t(fleet.liveState.key);

  const handleCopyPrimaryUrl = async (url: string) => {
    const ok = await copyTextToClipboard(url);
    if (!ok) {
      toast.error(t('actionFailed'));
      return;
    }
    setCopiedUrl(true);
    toast.success(t('overviewMetrics.urlCopied'));
    window.setTimeout(() => setCopiedUrl(false), 1800);
  };

  const isImportPrimary =
    !project.stopped &&
    tab !== 'logs' &&
    tab !== 'domains' &&
    tab !== 'settings';

  return (
    <>
      <nav
        aria-label={t('back')}
        className='flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground'
      >
        <Link
          href='/compute'
          className='inline-flex items-center gap-1 rounded-sm transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
        >
          <ArrowLeft className='size-3.5' aria-hidden='true' />
          <span>{t('applicationManagement')}</span>
        </Link>
        <span aria-hidden='true' className='text-border'>
          /
        </span>
        <span className='max-w-64 truncate font-medium text-foreground'>
          {project.name}
        </span>
        <span className='font-mono text-[11px] text-muted-foreground/80'>
          #{project.id}
        </span>
      </nav>

      <PageHeader
        icon={Cpu}
        title={project.name}
        badge={
          <StatusBadge tone={fleet.liveState.tone} dot={fleet.liveState.dot}>
            {liveBadgeLabel}
          </StatusBadge>
        }
        description={
          <span className='flex flex-wrap items-center gap-x-3 gap-y-1.5'>
            {primaryEndpoint?.url ? (
              <span className='inline-flex items-center gap-1'>
                <Globe className='size-3 text-muted-foreground' aria-hidden />
                {primaryEndpoint.routable ? (
                  <a
                    href={primaryEndpoint.url}
                    target='_blank'
                    rel='noreferrer noopener'
                    className='font-mono text-foreground underline-offset-4 hover:text-primary hover:underline'
                  >
                    {primaryEndpoint.domain}
                  </a>
                ) : (
                  <span className='font-mono text-foreground'>
                    {primaryEndpoint.domain}
                  </span>
                )}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <button
                      type='button'
                      aria-label={t('overviewMetrics.copyUrl')}
                      onClick={() =>
                        void handleCopyPrimaryUrl(primaryEndpoint.url!)
                      }
                      className='inline-flex size-5 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
                    >
                      {copiedUrl ? (
                        <Check className='size-3 text-success' aria-hidden />
                      ) : (
                        <Copy className='size-3' aria-hidden />
                      )}
                    </button>
                  </TooltipTrigger>
                  <TooltipContent>
                    {copiedUrl
                      ? common('copied')
                      : t('overviewMetrics.copyUrl')}
                  </TooltipContent>
                </Tooltip>
              </span>
            ) : null}
            {targetVersions.length > 0 ? (
              <span className='inline-flex items-center gap-1'>
                <Layers className='size-3 text-muted-foreground' aria-hidden />
                <span className='font-mono text-foreground'>
                  {targetVersions.map((id) => `#${id}`).join(', ')}
                </span>
              </span>
            ) : null}
            {fleet.targets.length > 0 ? (
              <span>
                {t('configuredRegionsCount', { count: fleet.targets.length })}
              </span>
            ) : null}
            <time
              dateTime={project.updated_at}
              title={format.dateTime(updatedAt, {
                dateStyle: 'medium',
                timeStyle: 'short',
              })}
              className='tabular-nums'
            >
              {t('overviewMetrics.updatedRelative', {
                time: format.relativeTime(updatedAt, now),
              })}
            </time>
          </span>
        }
        actions={
          <div className='flex flex-wrap items-center gap-2'>
            {primaryEndpoint?.routable && primaryEndpoint.url ? (
              <Button size='sm' variant='outline' asChild>
                <a
                  href={primaryEndpoint.url}
                  target='_blank'
                  rel='noreferrer noopener'
                >
                  <ExternalLink data-icon='inline-start' />
                  {t('visit')}
                </a>
              </Button>
            ) : null}
            {fleet.targets.length > 0 ? (
              project.stopped ? (
                <Button
                  size='sm'
                  disabled={lifecycle.isPending}
                  onClick={() => lifecycle.mutate('start')}
                >
                  {pendingAction === 'start' ? (
                    <Spinner data-icon='inline-start' aria-hidden />
                  ) : (
                    <Play data-icon='inline-start' />
                  )}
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
                    {pendingAction === 'restart' ? (
                      <Spinner data-icon='inline-start' aria-hidden />
                    ) : (
                      <RotateCw data-icon='inline-start' />
                    )}
                    {t('runtimeActions.restart')}
                  </Button>
                  <Button
                    size='sm'
                    variant='outline'
                    className='hover:border-destructive/40 hover:text-destructive'
                    disabled={lifecycle.isPending}
                    onClick={() => lifecycle.mutate('stop')}
                  >
                    {pendingAction === 'stop' ? (
                      <Spinner data-icon='inline-start' aria-hidden />
                    ) : (
                      <Square data-icon='inline-start' />
                    )}
                    {t('runtimeActions.stop')}
                  </Button>
                </>
              )
            ) : null}
            {fleet.targets.length > 0 ? (
              <span
                aria-hidden='true'
                className='hidden h-4 w-px bg-border sm:inline-block'
              />
            ) : null}
            <Button
              size='sm'
              variant={isImportPrimary ? 'default' : 'outline'}
              onClick={() => setImportOpen(true)}
            >
              <Upload data-icon='inline-start' />
              {t('import')}
            </Button>
          </div>
        }
      />

      <Tabs value={tab} onValueChange={selectTab} className='gap-4'>
        <div className='border-b border-dashed'>
          <TabsList
            variant='line'
            className='h-auto max-w-full flex-wrap justify-start gap-x-5 gap-y-1 p-0 pb-1.5'
          >
            {sections.map((section) => {
              const Icon = SECTION_ICONS[section];
              const count =
                section === 'domains' && fleet.routeQuery.isSuccess
                  ? fleet.endpoints.length
                  : section === 'deployments' && fleet.targets.length > 0
                    ? fleet.targets.length
                    : undefined;
              return (
                <TabsTrigger
                  key={section}
                  value={section}
                  className='h-auto flex-none gap-1.5 px-0.5 py-1.5 text-xs font-medium after:bottom-[-7px]'
                >
                  <Icon className='size-3.5' aria-hidden='true' />
                  <span>{t(section)}</span>
                  {count !== undefined && count > 0 ? (
                    <span className='rounded-full bg-muted px-1.5 py-0.5 text-[10px] leading-none font-medium text-muted-foreground tabular-nums'>
                      {count}
                    </span>
                  ) : null}
                </TabsTrigger>
              );
            })}
          </TabsList>
        </div>

        <TabsContent value='overview'>
          <OverviewTab
            project={project}
            fleet={fleet}
            onEditTarget={editTarget}
            onImport={() => setImportOpen(true)}
            onDeployVersion={(deploymentId) => setTargetEdit({ deploymentId })}
            onNavigateTab={selectTab}
          />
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
    <PageContainer compact className='gap-4'>
      {!valid ? (
        <EmptyStateWithBorder
          description={t('invalidProject')}
          action={
            <Button asChild variant='outline' size='sm'>
              <Link href='/compute'>
                <ArrowLeft data-icon='inline-start' />
                {t('back')}
              </Link>
            </Button>
          }
        />
      ) : query.isLoading ? (
        <LoadingStateWithBorder />
      ) : !project ? (
        <>
          <Button asChild variant='ghost' size='sm' className='self-start'>
            <Link href='/compute'>
              <ArrowLeft data-icon='inline-start' />
              {t('back')}
            </Link>
          </Button>
          <ErrorInline
            message={getErrorMessage(query.error, common('loadFailed'))}
            onRetry={() => void query.refetch()}
          />
        </>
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
        <PageContainer compact>
          <LoadingStateWithBorder />
        </PageContainer>
      }
    >
      <Detail />
    </Suspense>
  );
}
