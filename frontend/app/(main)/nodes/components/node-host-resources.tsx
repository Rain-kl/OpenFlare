'use client';

import { useTranslations } from 'next-intl';

import { ErrorInline, LoadingStateWithBorder } from '@/components/common';
import { getErrorMessage } from '@/lib/utils';

import { DiskIOTrendChart } from './disk-io-trend-chart';
import { NodeHardwareOverview } from './node-hardware-overview';
import { NodeLoadDashboard } from './node-load-dashboard';
import { useNodeObservabilityQuery } from './node-observability-query';

export function NodeHostResources({ nodeId }: { nodeId: number }) {
  const t = useTranslations('nodes');
  const query = useNodeObservabilityQuery(nodeId);

  if (query.isPending) {
    return <LoadingStateWithBorder description={t('obs.loading')} />;
  }
  if (query.isError) {
    return (
      <ErrorInline
        message={getErrorMessage(query.error, t('requestFailed'))}
        onRetry={() => void query.refetch()}
      />
    );
  }

  const { profile, metric_snapshots, trends } = query.data;
  return (
    <div className='flex flex-col gap-6'>
      <NodeHardwareOverview
        profile={profile}
        latestMetric={metric_snapshots.at(-1) ?? null}
      />
      <NodeLoadDashboard nodeId={nodeId} profile={profile} />
      <DiskIOTrendChart points={trends?.disk_io_24h ?? []} />
    </div>
  );
}
