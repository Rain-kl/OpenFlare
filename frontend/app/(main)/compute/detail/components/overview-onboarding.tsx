'use client';

import { ArrowRight, CheckCircle2, Package, Play, Upload } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import type { ComputeDeployment } from '@/lib/services/openflare/compute';
import { cn } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

import type { ComputeDetailTab } from '../page';

export function OverviewOnboarding({
  latestPackage,
  boundDomainsCount,
  onImport,
  onDeployVersion,
  onNavigateTab,
}: {
  latestPackage?: ComputeDeployment;
  boundDomainsCount: number;
  onImport: () => void;
  onDeployVersion: (deploymentId: number) => void;
  onNavigateTab: (tab: ComputeDetailTab) => void;
}) {
  const t = useTranslations('compute');

  return (
    <section
      aria-labelledby='compute-onboarding-heading'
      className='overflow-hidden rounded-lg border border-dashed bg-muted/15'
    >
      <div className='flex flex-wrap items-center justify-between gap-2 border-b border-dashed px-4 py-2.5'>
        <div className='flex items-center gap-2'>
          <Package
            className='size-4 shrink-0 text-primary'
            aria-hidden='true'
          />
          <h2 id='compute-onboarding-heading' className='text-sm font-semibold'>
            {t('overviewMetrics.onboardingTitle')}
          </h2>
        </div>
        <span className='text-xs text-muted-foreground'>
          {t('overviewMetrics.onboardingSubtitle')}
        </span>
      </div>
      <ol className='grid grid-cols-1 divide-y divide-dashed md:grid-cols-3 md:divide-x md:divide-y-0'>
        <li className='flex flex-col justify-between gap-3 p-4'>
          <div className='flex items-start gap-2.5'>
            {latestPackage ? (
              <CheckCircle2
                className='mt-0.5 size-4 shrink-0 text-success'
                aria-hidden='true'
              />
            ) : (
              <span className='mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-full border border-dashed border-primary text-[10px] font-semibold text-primary tabular-nums'>
                1
              </span>
            )}
            <div className='min-w-0'>
              <p className='text-sm font-medium'>
                {t('overviewMetrics.stepImportTitle')}
              </p>
              <p className='mt-0.5 text-xs text-muted-foreground'>
                {latestPackage
                  ? t('overviewMetrics.stepImportDone', {
                      version: latestPackage.id,
                      size: formatBytes(latestPackage.package_size),
                    })
                  : t('overviewMetrics.stepImportDesc')}
              </p>
            </div>
          </div>
          {!latestPackage ? (
            <div>
              <Button size='xs' variant='outline' onClick={onImport}>
                <Upload data-icon='inline-start' />
                {t('import')}
              </Button>
            </div>
          ) : null}
        </li>

        <li className='flex flex-col justify-between gap-3 p-4'>
          <div className='flex items-start gap-2.5'>
            <span
              className={cn(
                'mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-full border border-dashed text-[10px] font-semibold tabular-nums',
                latestPackage
                  ? 'border-primary text-primary'
                  : 'border-border text-muted-foreground',
              )}
            >
              2
            </span>
            <div className='min-w-0'>
              <p className='text-sm font-medium'>
                {t('overviewMetrics.stepDeployTitle')}
              </p>
              <p className='mt-0.5 text-xs text-muted-foreground'>
                {t('overviewMetrics.stepDeployDesc')}
              </p>
            </div>
          </div>
          {latestPackage && !latestPackage.package_retired ? (
            <div>
              <Button
                size='xs'
                variant='outline'
                onClick={() => onDeployVersion(latestPackage.id)}
              >
                <Play data-icon='inline-start' />
                {t('overviewMetrics.deployVersion', {
                  version: latestPackage.id,
                })}
              </Button>
            </div>
          ) : null}
        </li>

        <li className='flex flex-col justify-between gap-3 p-4'>
          <div className='flex items-start gap-2.5'>
            {boundDomainsCount > 0 ? (
              <CheckCircle2
                className='mt-0.5 size-4 shrink-0 text-success'
                aria-hidden='true'
              />
            ) : (
              <span className='mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-full border border-dashed border-border text-[10px] font-semibold text-muted-foreground tabular-nums'>
                3
              </span>
            )}
            <div className='min-w-0'>
              <p className='text-sm font-medium'>
                {t('overviewMetrics.stepDomainTitle')}
              </p>
              <p className='mt-0.5 text-xs text-muted-foreground'>
                {boundDomainsCount > 0
                  ? t('boundDomains', { count: boundDomainsCount })
                  : t('overviewMetrics.stepDomainDesc')}
              </p>
            </div>
          </div>
          <div>
            <Button
              size='xs'
              variant='ghost'
              onClick={() => onNavigateTab('domains')}
            >
              {boundDomainsCount > 0 ? t('manageDomains') : t('bindDomain')}
              <ArrowRight data-icon='inline-end' />
            </Button>
          </div>
        </li>
      </ol>
    </section>
  );
}
