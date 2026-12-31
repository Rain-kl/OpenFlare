'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Gauge, RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyState,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  SearchInput,
  SectionCard,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import { AccessLogService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';
import { formatBytes } from '@/lib/utils/metrics';

type RangeHours = 1 | 6 | 24 | 168;

const RANGE_OPTIONS: Array<{
  value: RangeHours;
  labelKey: 'range1h' | 'range6h' | 'range24h' | 'range7d';
}> = [
  { value: 1, labelKey: 'range1h' },
  { value: 6, labelKey: 'range6h' },
  { value: 24, labelKey: 'range24h' },
  { value: 168, labelKey: 'range7d' },
];

function formatPercent(value: number): string {
  return `${value.toFixed(2)}%`;
}

export function CacheAnalyticsView() {
  const t = useTranslations('cacheAnalytics');
  const tReasons = useTranslations('accessLogs.cacheReason');
  const [hours, setHours] = useState<RangeHours>(24);
  const [hostDraft, setHostDraft] = useState('');
  const [appliedHost, setAppliedHost] = useState('');

  const analyticsQuery = useQuery({
    queryKey: ['openflare', 'cache-analytics', hours, appliedHost],
    queryFn: () =>
      AccessLogService.getCacheAnalytics({
        hours,
        host: appliedHost || undefined,
        limit: 20,
      }),
  });

  const reasonLabel = (code: string) => {
    if (!code) {
      return '-';
    }
    return tReasons.has(code) ? tReasons(code) : code;
  };

  const applyHostFilter = () => {
    setAppliedHost(hostDraft.trim());
  };

  const summary = analyticsQuery.data?.summary;
  const reasons = analyticsQuery.data?.uncached_reasons ?? [];
  const assets = analyticsQuery.data?.repeated_origin_assets ?? [];
  const hasTraffic = (summary?.total_requests ?? 0) > 0;

  return (
    <PageContainer className='space-y-6'>
      <PageHeader
        icon={Gauge}
        title={t('title')}
        description={t('description')}
      />

      <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
        <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
          <form
            className='flex items-center gap-2'
            onSubmit={(event) => {
              event.preventDefault();
              applyHostFilter();
            }}
          >
            <SearchInput
              data-testid='cache-analytics-host-input'
              value={hostDraft}
              placeholder={t('hostPlaceholder')}
              onValueChange={setHostDraft}
              onClear={() => setAppliedHost('')}
            />
            <Button
              type='submit'
              variant='dashed'
              size='sm'
              data-testid='cache-analytics-apply-host'
            >
              {t('filterApply')}
            </Button>
          </form>

          <Select
            value={String(hours)}
            onValueChange={(value) => setHours(Number(value) as RangeHours)}
          >
            <SelectTrigger
              data-testid='cache-analytics-range'
              className='w-32 border-dashed'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {RANGE_OPTIONS.map((option) => (
                <SelectItem
                  key={option.value}
                  value={String(option.value)}
                  data-testid={`cache-analytics-range-${option.value}`}
                >
                  {t(option.labelKey)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <Button
          type='button'
          variant='dashed'
          size='sm'
          data-testid='cache-analytics-refresh'
          disabled={analyticsQuery.isFetching}
          onClick={() => void analyticsQuery.refetch()}
        >
          <RefreshCw className='size-4' aria-hidden='true' />
          {t('refresh')}
        </Button>
      </div>

      {analyticsQuery.isLoading ? (
        <LoadingStateWithBorder />
      ) : analyticsQuery.isError ? (
        <ErrorInline
          message={getErrorMessage(analyticsQuery.error)}
          onRetry={() => void analyticsQuery.refetch()}
        />
      ) : !summary || !hasTraffic ? (
        <div
          data-testid='cache-analytics-empty'
          className='rounded-lg border border-dashed bg-background p-8'
        >
          <EmptyState
            title={t('emptyTitle')}
            description={appliedHost ? t('emptyFilteredDesc') : t('emptyDesc')}
          />
        </div>
      ) : (
        <div className='space-y-6'>
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-5'>
            <div className='rounded-lg border border-dashed bg-background p-4'>
              <div className='text-xs text-muted-foreground'>
                {t('overallHitRate')}
              </div>
              <div
                data-testid='cache-analytics-overall-rate'
                className='mt-2 text-2xl font-semibold tabular-nums'
              >
                {formatPercent(summary.overall_hit_rate)}
              </div>
              <div className='mt-1 text-xs text-muted-foreground tabular-nums'>
                {t('hitOfTotal', {
                  hits: summary.hit_requests,
                  total: summary.total_requests,
                })}
              </div>
            </div>

            <div className='rounded-lg border border-dashed bg-background p-4'>
              <div className='text-xs text-muted-foreground'>
                {t('eligibleHitRate')}
              </div>
              <div
                data-testid='cache-analytics-eligible-rate'
                className='mt-2 text-2xl font-semibold tabular-nums'
              >
                {formatPercent(summary.eligible_hit_rate)}
              </div>
              <div className='mt-1 text-xs text-muted-foreground tabular-nums'>
                {t('eligibleSub', {
                  hits: summary.hit_requests,
                  eligible: summary.eligible_requests,
                })}
              </div>
            </div>

            <div className='rounded-lg border border-dashed bg-background p-4'>
              <div className='text-xs text-muted-foreground'>
                {t('bandwidthHitRate')}
              </div>
              <div
                data-testid='cache-analytics-bandwidth-rate'
                className='mt-2 text-2xl font-semibold tabular-nums'
              >
                {formatPercent(summary.bandwidth_hit_rate)}
              </div>
              <div className='mt-1 text-xs text-muted-foreground tabular-nums'>
                {formatBytes(summary.hit_bytes)} /{' '}
                {formatBytes(summary.total_bytes)}
              </div>
            </div>

            <div className='rounded-lg border border-dashed bg-background p-4'>
              <div className='text-xs text-muted-foreground'>
                {t('localVsMeshShare')}
              </div>
              <div
                data-testid='cache-analytics-mesh-share'
                className='mt-2 text-lg font-semibold tabular-nums'
              >
                {formatPercent(summary.local_hit_share)} /{' '}
                {formatPercent(summary.mesh_hit_share)}
              </div>
              <div className='mt-1 text-xs text-muted-foreground tabular-nums'>
                {t('localMeshCounts', {
                  local: summary.local_hit_requests,
                  mesh: summary.mesh_hit_requests,
                })}
              </div>
            </div>

            <div className='rounded-lg border border-dashed bg-background p-4'>
              <div className='text-xs text-muted-foreground'>
                {t('requestBreakdown')}
              </div>
              <div
                data-testid='cache-analytics-origin-count'
                className='mt-2 text-lg font-semibold tabular-nums'
              >
                {summary.origin_requests} / {summary.bypass_requests}
              </div>
              <div className='mt-1 text-xs text-muted-foreground'>
                {t('originBypassLabel')}
              </div>
            </div>
          </div>

          <SectionCard
            title={t('uncachedReasonsTitle')}
            description={t('uncachedReasonsDesc')}
          >
            {reasons.length === 0 ? (
              <EmptyState title={t('noReasons')} />
            ) : (
              <DataTableFrame>
                <Table data-testid='cache-analytics-reasons-table'>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('colReason')}</TableHead>
                      <TableHead>{t('colReasonCode')}</TableHead>
                      <TableHead className='text-right'>
                        {t('colCount')}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {reasons.map((item) => (
                      <TableRow key={item.reason}>
                        <TableCell>{reasonLabel(item.reason)}</TableCell>
                        <TableCell className='font-mono text-xs text-muted-foreground'>
                          {item.reason}
                        </TableCell>
                        <TableCell className='text-right tabular-nums'>
                          {item.count}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTableFrame>
            )}
          </SectionCard>

          <SectionCard
            title={t('repeatedAssetsTitle')}
            description={t('repeatedAssetsDesc')}
          >
            {assets.length === 0 ? (
              <EmptyState title={t('noAssets')} />
            ) : (
              <DataTableFrame>
                <Table data-testid='cache-analytics-assets-table'>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('colHost')}</TableHead>
                      <TableHead>{t('colPath')}</TableHead>
                      <TableHead className='text-right'>
                        {t('colMissCount')}
                      </TableHead>
                      <TableHead className='text-right'>
                        {t('colOriginBytes')}
                      </TableHead>
                      <TableHead>{t('colLastReason')}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {assets.map((asset) => (
                      <TableRow key={`${asset.host}\0${asset.path}`}>
                        <TableCell className='font-mono text-xs'>
                          {asset.host}
                        </TableCell>
                        <TableCell className='max-w-md truncate font-mono text-xs'>
                          {asset.path}
                        </TableCell>
                        <TableCell className='text-right tabular-nums'>
                          {asset.miss_count}
                        </TableCell>
                        <TableCell className='text-right tabular-nums'>
                          {formatBytes(asset.origin_bytes)}
                        </TableCell>
                        <TableCell className='text-xs text-muted-foreground'>
                          {reasonLabel(asset.last_reason ?? '')}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTableFrame>
            )}
          </SectionCard>
        </div>
      )}
    </PageContainer>
  );
}
