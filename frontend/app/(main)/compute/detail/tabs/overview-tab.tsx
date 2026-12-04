'use client';

import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowRight,
  Check,
  Copy,
  ExternalLink,
  Globe,
  Layers,
  Lock,
  SlidersHorizontal,
  Upload,
} from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingState,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Progress } from '@/components/ui/progress';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  ComputeService,
  type ComputeProject,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';
import { cn, copyTextToClipboard, formatDateTime } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

import {
  normalizeComputeMetricBuckets,
  summarizeComputeMetricBuckets,
} from '../components/compute-detail-utils';
import { OverviewExecutionPulse } from '../components/overview-execution-pulse';
import { OverviewOnboarding } from '../components/overview-onboarding';
import { OverviewRegionsTable } from '../components/overview-regions-table';
import type { ComputeFleetState } from '../components/use-compute-fleet';
import type { ComputeDetailTab } from '../page';

export function OverviewTab({
  project,
  fleet,
  onEditTarget,
  onImport,
  onDeployVersion,
  onNavigateTab,
}: {
  project: ComputeProject;
  fleet: ComputeFleetState;
  onEditTarget: (target: ComputeTarget) => void;
  onImport: () => void;
  onDeployVersion: (deploymentId: number) => void;
  onNavigateTab: (tab: ComputeDetailTab) => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const locale = useLocale();
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const hasTargets = fleet.targets.length > 0;
  const executionQuery = useQuery({
    queryKey: ['openflare', 'compute-execution-metrics', project.id, 24, 0, ''],
    queryFn: () => ComputeService.getMetrics(project.id, 24, 0, ''),
    enabled: hasTargets,
  });

  const metricRows = useMemo(
    () => normalizeComputeMetricBuckets(executionQuery.data, 24),
    [executionQuery.data],
  );
  const metricSummary = useMemo(
    () => summarizeComputeMetricBuckets(metricRows),
    [metricRows],
  );

  const countFmt = new Intl.NumberFormat(locale);
  const msFmt = new Intl.NumberFormat(locale, {
    style: 'unit',
    unit: 'millisecond',
    maximumFractionDigits: 2,
  });
  const pctFmt = new Intl.NumberFormat(locale, {
    maximumFractionDigits: 1,
  });

  const regionName = (regionId: number) =>
    regionId === 0
      ? t('mainRegion')
      : (fleet.tagsQuery.data?.find((tag) => tag.id === regionId)?.name ??
        `#${regionId}`);

  const primaryRegion = fleet.regions[0];
  const primaryDeployment = primaryRegion?.deployment ?? fleet.history[0];
  const distinctTargetVersions = [
    ...new Set(fleet.targets.map((item) => item.deployment_id)),
  ];
  const extraTargetVersionsCount = Math.max(
    0,
    distinctTargetVersions.length - 1,
  );

  const readinessPercent =
    !project.stopped && fleet.totalInstances > 0
      ? (fleet.readyInstances / fleet.totalInstances) * 100
      : 0;

  const copyValue = async (key: string, value: string, successText: string) => {
    const ok = await copyTextToClipboard(value);
    if (!ok) {
      toast.error(t('actionFailed'));
      return;
    }
    setCopiedKey(key);
    toast.success(successText);
    window.setTimeout(() => {
      setCopiedKey((current) => (current === key ? null : current));
    }, 1800);
  };

  const visibleEndpoints = fleet.endpoints.slice(0, 4);
  const remainingEndpoints = Math.max(
    0,
    fleet.endpoints.length - visibleEndpoints.length,
  );
  const latestPackage = fleet.history[0];

  return (
    <div className='flex flex-col gap-5'>
      {fleet.hasPartialError ? (
        <ErrorInline
          message={t('overviewPartial')}
          onRetry={() => fleet.refetchAll()}
        />
      ) : null}

      {!hasTargets ? (
        <OverviewOnboarding
          latestPackage={latestPackage}
          boundDomainsCount={fleet.endpoints.length}
          onImport={onImport}
          onDeployVersion={onDeployVersion}
          onNavigateTab={onNavigateTab}
        />
      ) : (
        <section aria-label={t('overviewMetrics.telemetryLabel')}>
          <dl className='grid grid-cols-1 overflow-hidden rounded-lg border border-dashed bg-background sm:grid-cols-2 lg:grid-cols-4'>
            <div className='flex flex-col justify-between gap-2 border-b border-dashed p-4 sm:border-r lg:border-b-0'>
              <div className='flex items-center justify-between gap-2'>
                <dt className='text-xs text-muted-foreground'>
                  {t('overviewMetrics.serviceReadiness')}
                </dt>
                <span className='text-[11px] text-muted-foreground tabular-nums'>
                  {t('configuredRegionsCount', {
                    count: fleet.targets.length,
                  })}
                </span>
              </div>
              <dd className='flex flex-col gap-2'>
                <div className='flex items-baseline gap-1.5 tabular-nums'>
                  <span className='text-2xl font-semibold tracking-tight'>
                    {fleet.loadingInstances
                      ? '—'
                      : `${fleet.readyInstances} / ${fleet.totalInstances}`}
                  </span>
                  <span className='text-xs text-muted-foreground'>
                    {t('overviewMetrics.instancesUnit')}
                  </span>
                </div>
                <Progress
                  value={fleet.loadingInstances ? 0 : readinessPercent}
                  className='h-1.5'
                  aria-label={t('overviewMetrics.serviceReadiness')}
                />
              </dd>
            </div>

            <div className='flex flex-col justify-between gap-2 border-b border-dashed p-4 lg:border-r lg:border-b-0'>
              <div className='flex items-center justify-between gap-2'>
                <dt className='text-xs text-muted-foreground'>
                  {t('overviewMetrics.executions24h')}
                </dt>
                <span className='text-[11px] text-muted-foreground'>
                  {t('hours', { count: 24 })}
                </span>
              </div>
              <dd className='flex flex-col gap-1'>
                <span className='text-2xl font-semibold tracking-tight tabular-nums'>
                  {executionQuery.isPending
                    ? '—'
                    : countFmt.format(metricSummary.calls)}
                </span>
                <span
                  className={cn(
                    'text-xs tabular-nums',
                    metricSummary.errors > 0
                      ? 'text-destructive'
                      : metricSummary.calls > 0
                        ? 'text-success'
                        : 'text-muted-foreground',
                  )}
                >
                  {executionQuery.isPending
                    ? t('overviewMetrics.loadingTelemetry')
                    : metricSummary.errors > 0
                      ? t('overviewMetrics.failuresRate', {
                          count: countFmt.format(metricSummary.errors),
                          rate: pctFmt.format(metricSummary.errorRate),
                        })
                      : metricSummary.calls > 0
                        ? t('overviewMetrics.zeroFailures')
                        : t('noExecutions')}
                </span>
              </dd>
            </div>

            <div className='flex flex-col justify-between gap-2 border-b border-dashed p-4 sm:border-r sm:border-b-0'>
              <dt className='text-xs text-muted-foreground'>
                {t('meanElapsed')}
              </dt>
              <dd className='flex flex-col gap-1'>
                <span className='text-2xl font-semibold tracking-tight tabular-nums'>
                  {executionQuery.isPending || metricSummary.calls === 0
                    ? '—'
                    : msFmt.format(metricSummary.meanElapsedMs)}
                </span>
                <span className='text-xs text-muted-foreground tabular-nums'>
                  {metricSummary.calls > 0
                    ? t('overviewMetrics.meanCpuReadout', {
                        value: msFmt.format(metricSummary.meanCpuMs),
                      })
                    : t('overviewMetrics.noLatencySample')}
                </span>
              </dd>
            </div>

            <div className='flex flex-col justify-between gap-2 p-4'>
              <div className='flex items-center justify-between gap-2'>
                <dt className='text-xs text-muted-foreground'>
                  {t('domains')}
                </dt>
                <button
                  type='button'
                  onClick={() => onNavigateTab('domains')}
                  className='inline-flex items-center gap-0.5 text-xs text-primary underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
                >
                  {t('manageDomains')}
                  <ArrowRight className='size-3' aria-hidden='true' />
                </button>
              </div>
              <dd className='flex flex-col gap-1'>
                <span className='text-2xl font-semibold tracking-tight tabular-nums'>
                  {fleet.routeQuery.isPending ? '—' : fleet.endpoints.length}
                </span>
                <span className='truncate font-mono text-xs text-muted-foreground'>
                  {fleet.endpoints[0]?.domain ??
                    t('overviewMetrics.unboundDomainHint')}
                </span>
              </dd>
            </div>
          </dl>
        </section>
      )}

      <div className='grid grid-cols-1 gap-4 xl:grid-cols-12'>
        <section
          aria-labelledby='compute-release-panel'
          className='flex flex-col divide-y divide-dashed overflow-hidden rounded-lg border border-dashed bg-background xl:col-span-5'
        >
          <div className='flex flex-col gap-3 p-4'>
            <div className='flex items-center justify-between gap-2'>
              <div className='flex items-center gap-1.5'>
                <Layers
                  className='size-4 shrink-0 text-primary'
                  aria-hidden='true'
                />
                <h2
                  id='compute-release-panel'
                  className='text-sm font-semibold'
                >
                  {hasTargets
                    ? t('overviewMetrics.productionRelease')
                    : t('overviewMetrics.latestPackage')}
                </h2>
              </div>
              <Button
                type='button'
                variant='ghost'
                size='xs'
                onClick={() => onNavigateTab('deployments')}
              >
                {t('deploymentHistory')}
                <ArrowRight data-icon='inline-end' />
              </Button>
            </div>

            {primaryDeployment ? (
              <div className='flex flex-col gap-3'>
                <div className='flex flex-wrap items-center gap-2'>
                  <span className='font-mono text-base font-semibold tabular-nums'>
                    #{primaryDeployment.id}
                  </span>
                  {primaryDeployment.runtime ? (
                    <span className='rounded border border-dashed bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground'>
                      {primaryDeployment.runtime}
                    </span>
                  ) : null}
                  {hasTargets ? (
                    <StatusBadge
                      tone={fleet.liveState.tone}
                      dot={fleet.liveState.dot}
                    >
                      {fleet.liveState.key === 'healthy'
                        ? t('active')
                        : fleet.liveState.key === 'rolling'
                          ? t('rollingDeployment')
                          : fleet.liveState.key === 'degraded'
                            ? t('overviewMetrics.waitingReady')
                            : t(fleet.liveState.key)}
                    </StatusBadge>
                  ) : (
                    <StatusBadge tone='neutral'>{t('stored')}</StatusBadge>
                  )}
                  {extraTargetVersionsCount > 0 ? (
                    <span className='text-xs text-muted-foreground'>
                      {t('overviewMetrics.moreTargetVersions', {
                        count: extraTargetVersionsCount,
                      })}
                    </span>
                  ) : null}
                </div>

                <dl className='grid grid-cols-1 gap-x-4 gap-y-2.5 text-xs sm:grid-cols-2'>
                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>{t('source')}</dt>
                    <dd
                      className='mt-0.5 truncate font-medium text-foreground'
                      title={
                        primaryDeployment.source_ref ||
                        t(primaryDeployment.source || 'upload')
                      }
                    >
                      {t(primaryDeployment.source || 'upload')}
                      {primaryDeployment.source_ref ? (
                        <span className='ml-1 font-normal text-muted-foreground'>
                          · {primaryDeployment.source_ref}
                        </span>
                      ) : null}
                    </dd>
                  </div>

                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>
                      {t('overviewMetrics.packageChecksum')}
                    </dt>
                    <dd className='mt-0.5 flex items-center gap-1'>
                      <span
                        title={primaryDeployment.package_sha256}
                        className='truncate font-mono font-medium text-foreground'
                      >
                        {primaryDeployment.package_sha256.slice(0, 12)}
                      </span>
                      <span className='shrink-0 text-muted-foreground tabular-nums'>
                        · {formatBytes(primaryDeployment.package_size)}
                      </span>
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <button
                            type='button'
                            aria-label={t('overviewMetrics.copySha')}
                            onClick={() =>
                              void copyValue(
                                'sha',
                                primaryDeployment.package_sha256,
                                t('overviewMetrics.shaCopied'),
                              )
                            }
                            className='inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
                          >
                            {copiedKey === 'sha' ? (
                              <Check
                                className='size-3 text-success'
                                aria-hidden
                              />
                            ) : (
                              <Copy className='size-3' aria-hidden />
                            )}
                          </button>
                        </TooltipTrigger>
                        <TooltipContent>
                          {copiedKey === 'sha'
                            ? common('copied')
                            : t('overviewMetrics.copySha')}
                        </TooltipContent>
                      </Tooltip>
                    </dd>
                  </div>

                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>{t('created')}</dt>
                    <dd className='mt-0.5 font-medium text-foreground tabular-nums'>
                      {formatDateTime(primaryDeployment.created_at)}
                    </dd>
                  </div>

                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>
                      {t('overviewMetrics.intentRevision')}
                    </dt>
                    <dd className='mt-0.5 font-mono font-medium text-foreground tabular-nums'>
                      rev.{project.intent_revision}
                    </dd>
                  </div>
                </dl>
              </div>
            ) : fleet.deploymentsQuery.isPending ? (
              <LoadingState iconSize='sm' className='py-6' />
            ) : (
              <div className='flex flex-wrap items-center justify-between gap-2 py-2'>
                <p className='text-xs text-muted-foreground'>
                  {t('emptyDeployments')}
                </p>
                <Button size='xs' variant='outline' onClick={onImport}>
                  <Upload data-icon='inline-start' />
                  {t('import')}
                </Button>
              </div>
            )}
          </div>

          <div className='flex flex-1 flex-col gap-3 p-4'>
            <div className='flex items-center justify-between gap-2'>
              <div className='flex items-center gap-1.5'>
                <Globe
                  className='size-4 shrink-0 text-primary'
                  aria-hidden='true'
                />
                <h2 className='text-sm font-semibold'>
                  {t('overviewMetrics.edgeEndpoints')}
                </h2>
                {fleet.routeQuery.isSuccess && fleet.endpoints.length > 0 ? (
                  <span className='rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground tabular-nums'>
                    {fleet.endpoints.length}
                  </span>
                ) : null}
              </div>
              <Button
                type='button'
                variant='ghost'
                size='xs'
                onClick={() => onNavigateTab('domains')}
              >
                {fleet.endpoints.length > 0
                  ? t('manageDomains')
                  : t('bindDomain')}
                <ArrowRight data-icon='inline-end' />
              </Button>
            </div>

            {fleet.routeQuery.isPending ? (
              <LoadingState iconSize='sm' className='py-6' />
            ) : visibleEndpoints.length > 0 ? (
              <div className='flex flex-col'>
                <ul className='divide-y divide-dashed'>
                  {visibleEndpoints.map((endpoint) => {
                    const rowCopyKey = `domain-${endpoint.routeId}-${endpoint.domainId}`;
                    return (
                      <li
                        key={`${endpoint.routeId}:${endpoint.domainId}`}
                        className='flex items-center justify-between gap-2 py-2 first:pt-0 last:pb-0'
                      >
                        <div className='flex min-w-0 items-center gap-2'>
                          {endpoint.https ? (
                            <Lock
                              className='size-3.5 shrink-0 text-success'
                              aria-label='HTTPS'
                            />
                          ) : (
                            <Globe
                              className='size-3.5 shrink-0 text-muted-foreground'
                              aria-label='HTTP'
                            />
                          )}
                          <div className='min-w-0'>
                            {endpoint.routable && endpoint.url ? (
                              <a
                                href={endpoint.url}
                                target='_blank'
                                rel='noreferrer noopener'
                                className='block truncate font-mono text-xs font-medium text-foreground underline-offset-4 hover:text-primary hover:underline'
                              >
                                {endpoint.domain}
                              </a>
                            ) : (
                              <span className='block truncate font-mono text-xs font-medium text-foreground'>
                                {endpoint.domain}
                              </span>
                            )}
                            <span className='block truncate text-[11px] text-muted-foreground'>
                              {regionName(endpoint.regionId)} ·{' '}
                              {endpoint.siteName}
                            </span>
                          </div>
                        </div>
                        <ListActions align='end'>
                          {endpoint.url ? (
                            <ListActionButton
                              icon={copiedKey === rowCopyKey ? Check : Copy}
                              label={t('overviewMetrics.copyUrl')}
                              onClick={() =>
                                void copyValue(
                                  rowCopyKey,
                                  endpoint.url!,
                                  t('overviewMetrics.urlCopied'),
                                )
                              }
                            />
                          ) : null}
                          {endpoint.routable && endpoint.url ? (
                            <ListActionButton
                              icon={ExternalLink}
                              label={t('visit')}
                              href={endpoint.url}
                              external
                            />
                          ) : null}
                          <ListActionButton
                            icon={SlidersHorizontal}
                            label={t('site')}
                            href={`/proxy-routes/detail?id=${endpoint.routeId}`}
                          />
                        </ListActions>
                      </li>
                    );
                  })}
                </ul>
                {remainingEndpoints > 0 ? (
                  <button
                    type='button'
                    onClick={() => onNavigateTab('domains')}
                    className='mt-2 self-start text-xs text-primary underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
                  >
                    {t('overviewMetrics.viewAllDomains', {
                      count: fleet.endpoints.length,
                    })}
                  </button>
                ) : null}
              </div>
            ) : (
              <div className='flex flex-wrap items-center justify-between gap-2 py-2'>
                <p className='text-xs text-muted-foreground'>
                  {t('emptyDomains')}
                </p>
                <Button
                  size='xs'
                  variant='outline'
                  onClick={() => onNavigateTab('domains')}
                >
                  {t('bindDomain')}
                </Button>
              </div>
            )}
          </div>
        </section>

        <OverviewExecutionPulse
          hasTargets={hasTargets}
          isPending={executionQuery.isPending}
          isError={executionQuery.isError}
          error={executionQuery.error}
          rows={metricRows}
          onRetry={() => void executionQuery.refetch()}
          onNavigateTab={onNavigateTab}
        />
      </div>

      <OverviewRegionsTable
        project={project}
        regions={fleet.regions}
        regionName={regionName}
        nodesLoaded={fleet.nodesQuery.isSuccess}
        loading={fleet.loadingInstances}
        onEditTarget={onEditTarget}
        onImport={onImport}
        onNavigateDeployments={() => onNavigateTab('deployments')}
        hasPackages={fleet.history.length > 0}
      />
    </div>
  );
}
