'use client';

import { useState } from 'react';
import Link from 'next/link';
import { ArrowRight, MapPin, Settings2 } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  LoadingStateWithBorder,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Progress } from '@/components/ui/progress';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type {
  ComputeProject,
  ComputeTarget,
} from '@/lib/services/openflare/compute';
import { cn } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

import type { ComputeRegionSnapshot } from './compute-detail-utils';

function MiniCapacityBar({
  usedPercent,
  saturated = false,
}: {
  usedPercent: number;
  saturated?: boolean;
}) {
  const clamped = Math.max(0, Math.min(100, Math.round(usedPercent)));
  return (
    <div
      aria-hidden='true'
      className='h-1 w-16 overflow-hidden rounded-full bg-muted'
    >
      <div
        className={cn(
          'h-full rounded-full transition-all',
          saturated ? 'bg-warning' : 'bg-primary/70',
        )}
        style={{ width: `${clamped}%` }}
      />
    </div>
  );
}

export function OverviewRegionsTable({
  project,
  regions,
  regionName,
  nodesLoaded,
  loading,
  onEditTarget,
  onImport,
  onNavigateDeployments,
  hasPackages,
}: {
  project: ComputeProject;
  regions: ComputeRegionSnapshot[];
  regionName: (regionId: number) => string;
  nodesLoaded: boolean;
  loading: boolean;
  onEditTarget: (target: ComputeTarget) => void;
  onImport: () => void;
  onNavigateDeployments: () => void;
  hasPackages: boolean;
}) {
  const t = useTranslations('compute');
  const topology = useTranslations('networkTopology');
  const locale = useLocale();
  const [selectedRegion, setSelectedRegion] = useState<number | 'all'>('all');

  const activeFilter =
    selectedRegion === 'all' ||
    regions.some((item) => item.target.region_id === selectedRegion)
      ? selectedRegion
      : 'all';

  const visibleRegions =
    activeFilter === 'all'
      ? regions
      : regions.filter((item) => item.target.region_id === activeFilter);

  const totalInstances = regions.reduce((sum, item) => sum + item.total, 0);
  const readyInstances = regions.reduce((sum, item) => sum + item.ready, 0);
  const intFmt = new Intl.NumberFormat(locale);

  return (
    <section
      aria-labelledby='compute-overview-regions'
      className='flex flex-col gap-3'
    >
      <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <h2 id='compute-overview-regions' className='text-sm font-semibold'>
            {t('executionRegions')}
          </h2>
          {regions.length > 0 && !loading ? (
            <span className='text-xs text-muted-foreground tabular-nums'>
              {t('overviewMetrics.fleetSummary', {
                regions: regions.length,
                ready: readyInstances,
                total: totalInstances,
              })}
            </span>
          ) : null}
        </div>
        {regions.length > 1 ? (
          <div
            role='group'
            aria-label={t('executionRegion')}
            className='flex flex-wrap items-center gap-1'
          >
            <Button
              type='button'
              size='xs'
              variant={activeFilter === 'all' ? 'secondary' : 'ghost'}
              onClick={() => setSelectedRegion('all')}
            >
              {t('overviewMetrics.allRegions')}
            </Button>
            {regions.map(({ target, ready, total }) => (
              <Button
                key={target.region_id}
                type='button'
                size='xs'
                variant={
                  activeFilter === target.region_id ? 'secondary' : 'ghost'
                }
                onClick={() => setSelectedRegion(target.region_id)}
                className='gap-1.5'
              >
                <span className='max-w-32 truncate'>
                  {regionName(target.region_id)}
                </span>
                <span className='font-mono text-[10px] text-muted-foreground tabular-nums'>
                  {ready}/{total}
                </span>
              </Button>
            ))}
          </div>
        ) : null}
      </div>

      {!regions.length ? (
        <EmptyStateWithBorder
          compact
          description={t('noDeploymentTargets')}
          action={
            <div className='flex flex-wrap justify-center gap-2'>
              <Button size='sm' variant='outline' onClick={onImport}>
                {t('import')}
              </Button>
              {hasPackages ? (
                <Button
                  size='sm'
                  variant='ghost'
                  onClick={onNavigateDeployments}
                >
                  {t('viewDeployments')}
                </Button>
              ) : null}
            </div>
          }
        />
      ) : loading ? (
        <LoadingStateWithBorder />
      ) : (
        <DataTableFrame>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className='min-w-44'>{t('executor')}</TableHead>
                <TableHead>{t('state')}</TableHead>
                <TableHead>{t('servingVersion')}</TableHead>
                <TableHead>{t('cpuMillis')}</TableHead>
                <TableHead>{t('memoryAvailable')}</TableHead>
                <TableHead>{t('freeSlots')}</TableHead>
                <TableHead className='text-right'>{t('coremark')}</TableHead>
              </TableRow>
            </TableHeader>
            {visibleRegions.map(({ target, rows, ready, total, hasTarget }) => {
              const name = regionName(target.region_id);
              const progressValue =
                !project.stopped && total > 0 ? (ready / total) * 100 : 0;
              return (
                <TableBody
                  key={target.region_id}
                  className='[&_tr:last-child]:border-b'
                >
                  <TableRow className='bg-muted/35 hover:bg-muted/35'>
                    <TableHead
                      colSpan={7}
                      scope='rowgroup'
                      className='h-auto py-2 whitespace-normal'
                    >
                      <div className='flex flex-wrap items-center justify-between gap-2'>
                        <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
                          <span className='inline-flex items-center gap-1.5 font-semibold wrap-anywhere'>
                            <MapPin
                              className='size-3.5 shrink-0 text-primary'
                              aria-hidden='true'
                            />
                            {name}
                          </span>
                          <span className='rounded border border-dashed bg-background px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground'>
                            {t('targetVersion', {
                              version: target.deployment_id,
                            })}
                          </span>
                          {Boolean(target.executor_nodes?.length) ? (
                            <span className='text-xs font-normal text-muted-foreground'>
                              {t('selectExecutors')}
                            </span>
                          ) : null}
                        </div>
                        <div className='flex flex-wrap items-center gap-3'>
                          {!project.stopped && hasTarget && nodesLoaded ? (
                            <div className='flex items-center gap-2'>
                              <Progress
                                value={progressValue}
                                className='h-1.5 w-16'
                                aria-label={t('regionProgress', {
                                  ready,
                                  total,
                                })}
                              />
                              <span className='text-xs font-normal text-muted-foreground tabular-nums'>
                                {t('regionProgress', { ready, total })}
                              </span>
                            </div>
                          ) : (
                            <span className='text-xs font-normal text-muted-foreground'>
                              {project.stopped
                                ? t('stopped')
                                : t('unavailable')}
                            </span>
                          )}
                          <Button
                            variant='ghost'
                            size='xs'
                            onClick={() => onEditTarget(target)}
                            aria-label={`${name} · ${t('deploymentTargetSettings')}`}
                          >
                            <Settings2 data-icon='inline-start' />
                            {t('deploymentTargetSettings')}
                          </Button>
                        </div>
                      </div>
                    </TableHead>
                  </TableRow>
                  {rows.length === 0 ? (
                    <TableRow>
                      <TableCell
                        colSpan={7}
                        className='py-4 text-center text-xs text-muted-foreground'
                      >
                        {t(
                          hasTarget && nodesLoaded
                            ? 'noExecutors'
                            : 'unavailable',
                        )}
                      </TableCell>
                    </TableRow>
                  ) : null}
                  {rows.map((row) => {
                    const node = row.node;
                    const capacity = node?.compute_capacity;
                    const isVersionSkew =
                      !project.stopped &&
                      row.servingDeploymentId != null &&
                      row.servingDeploymentId !== target.deployment_id;
                    const statusBadge = project.stopped
                      ? {
                          tone: 'neutral' as const,
                          dot: true,
                          label: t('stopped'),
                        }
                      : row.unavailable
                        ? {
                            tone: 'neutral' as const,
                            dot: false,
                            label: t('unavailable'),
                          }
                        : row.ready
                          ? {
                              tone: 'success' as const,
                              dot: true,
                              label: topology('versionLoaded'),
                            }
                          : row.offline
                            ? {
                                tone: 'neutral' as const,
                                dot: true,
                                label: t('offlinePendingSync'),
                              }
                            : !hasTarget
                              ? {
                                  tone: 'neutral' as const,
                                  dot: false,
                                  label: t('unavailable'),
                                }
                              : row.servingDeploymentId
                                ? {
                                    tone: 'warning' as const,
                                    dot: true,
                                    label: t('rollingDeployment'),
                                  }
                                : {
                                    tone: 'info' as const,
                                    dot: true,
                                    label: t('rollingDeployment'),
                                  };

                    const memoryUsedPercent =
                      capacity && capacity.memory_limit_bytes > 0
                        ? ((capacity.memory_limit_bytes -
                            capacity.memory_available_bytes) /
                            capacity.memory_limit_bytes) *
                          100
                        : undefined;
                    const slotUsedPercent =
                      capacity && capacity.invocation_slots > 0
                        ? ((capacity.invocation_slots -
                            capacity.free_invocation_slots) /
                            capacity.invocation_slots) *
                          100
                        : undefined;

                    const nodeMeta = [capacity?.architecture, node?.ip]
                      .filter(Boolean)
                      .join(' · ');

                    return (
                      <TableRow key={row.nodeId}>
                        <TableCell className='max-w-60 whitespace-normal wrap-anywhere'>
                          <div className='flex flex-col gap-0.5'>
                            {node?.node_type === 'compute_node' ? (
                              <Link
                                href={`/network-topology?node=compute%3A${node.id}`}
                                className='font-medium text-primary underline-offset-4 hover:underline'
                                title={topology('diagnoseLink')}
                              >
                                {node.name}
                              </Link>
                            ) : (
                              <span className='font-medium'>
                                {node?.name ?? `#${row.nodeId}`}
                              </span>
                            )}
                            {nodeMeta ? (
                              <span className='font-mono text-[11px] text-muted-foreground'>
                                {nodeMeta}
                              </span>
                            ) : null}
                          </div>
                        </TableCell>
                        <TableCell>
                          <StatusBadge
                            tone={statusBadge.tone}
                            dot={statusBadge.dot}
                          >
                            {statusBadge.label}
                          </StatusBadge>
                        </TableCell>
                        <TableCell className='font-mono text-xs tabular-nums'>
                          {isVersionSkew ? (
                            <span className='inline-flex items-center gap-1'>
                              <span className='text-muted-foreground'>
                                #{row.servingDeploymentId}
                              </span>
                              <ArrowRight
                                className='size-3 text-warning'
                                aria-hidden='true'
                              />
                              <span className='font-medium text-foreground'>
                                #{target.deployment_id}
                              </span>
                            </span>
                          ) : row.servingDeploymentId ? (
                            `#${row.servingDeploymentId}`
                          ) : (
                            '—'
                          )}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity ? (
                            <div className='flex flex-col gap-0.5'>
                              <span>
                                {intFmt.format(capacity.effective_cpu_millis)}
                              </span>
                              {capacity.affinity_cores > 0 ? (
                                <span className='text-[11px] text-muted-foreground'>
                                  {t('overviewMetrics.cpuCores', {
                                    count: capacity.affinity_cores,
                                  })}
                                </span>
                              ) : null}
                            </div>
                          ) : (
                            '—'
                          )}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity ? (
                            <div className='flex flex-col gap-1'>
                              <span className='text-xs'>
                                {formatBytes(capacity.memory_available_bytes)}
                                {capacity.memory_limit_bytes > 0 ? (
                                  <span className='text-muted-foreground'>
                                    {' '}
                                    / {formatBytes(capacity.memory_limit_bytes)}
                                  </span>
                                ) : null}
                              </span>
                              {memoryUsedPercent !== undefined ? (
                                <MiniCapacityBar
                                  usedPercent={memoryUsedPercent}
                                  saturated={memoryUsedPercent >= 85}
                                />
                              ) : null}
                            </div>
                          ) : (
                            '—'
                          )}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {capacity ? (
                            <div className='flex flex-col gap-1'>
                              <span className='text-xs'>
                                {capacity.free_invocation_slots} /{' '}
                                {capacity.invocation_slots}
                              </span>
                              {slotUsedPercent !== undefined ? (
                                <MiniCapacityBar
                                  usedPercent={slotUsedPercent}
                                  saturated={
                                    capacity.free_invocation_slots === 0
                                  }
                                />
                              ) : null}
                            </div>
                          ) : (
                            '—'
                          )}
                        </TableCell>
                        <TableCell className='text-right font-mono text-xs tabular-nums'>
                          {capacity?.benchmark
                            ? intFmt.format(
                                Math.round(
                                  capacity.benchmark.iterations_per_second,
                                ),
                              )
                            : '—'}
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              );
            })}
          </Table>
        </DataTableFrame>
      )}
    </section>
  );
}
