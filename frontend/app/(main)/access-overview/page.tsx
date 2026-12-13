'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { PageContainer } from '@/components/common';
import { AccessLogService } from '@/lib/services/openflare';
import { AccessLogHeader } from '../access-logs/components/access-log-header';
import type { OverviewRangeHours } from '../access-logs/components/access-log-utils';
import { OverviewTab } from '../access-logs/components/overview-tab';

export default function AccessOverviewPage() {
  const t = useTranslations('layout');
  const [hours, setHours] = useState<OverviewRangeHours>(24);
  const [hosts, setHosts] = useState<string[]>([]);
  const overview = useQuery({
    queryKey: ['openflare', 'access-logs', 'overview', hours, hosts],
    queryFn: () =>
      AccessLogService.getOverview({
        hours,
        hosts: hosts.length ? hosts : undefined,
      }),
  });
  const refresh = () => void overview.refetch();
  return (
    <PageContainer>
      <AccessLogHeader
        title={t('nav.accessOverview')}
        description={t('search.items.accessOverviewDesc')}
        refreshing={overview.isFetching}
        onRefresh={refresh}
      />
      <OverviewTab
        data={overview.data}
        loading={overview.isLoading}
        error={overview.error instanceof Error ? overview.error : null}
        hours={hours}
        hosts={hosts}
        onHoursChange={setHours}
        onHostsChange={setHosts}
        onRetry={refresh}
      />
    </PageContainer>
  );
}
