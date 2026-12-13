'use client';

import Link from 'next/link';
import { Suspense, useCallback, useEffect, useState } from 'react';
import { redirect, useSearchParams } from 'next/navigation';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { LoadingStateWithBorder, PageContainer } from '@/components/common';
import { Button } from '@/components/ui/button';
import { AccessLogService } from '@/lib/services/openflare';

import { AccessLogFilters } from './components/access-log-filters';
import {
  type OverviewRangeHours,
  parseSortValue,
  type SearchDraft,
} from './components/access-log-utils';
import { AccessLogHeader } from './components/access-log-header';
import { DetailTab } from './components/detail-tab';
import {
  buildIpSummaryTimeParams,
  defaultLocalRangeForHours,
  IpTab,
  type IpTabTimeMode,
} from './components/ip-tab';
import { RequestWorkbench } from './components/request-workbench';

const emptyDraft: SearchDraft = {
  nodeId: '',
  remoteAddr: '',
  host: '',
  path: '',
  statusCode: '',
  since: '',
  until: '',
};

function AccessLogsPageContent() {
  const params = useSearchParams();
  const tab = params.get('tab');
  if (tab === 'ips' || tab === 'list') return <LegacyAccessLogs tab={tab} />;
  if (tab !== null) redirect('/access-overview');
  return (
    <RequestWorkbench key={params.toString()} initial={params.toString()} />
  );
}

function LegacyAccessLogs({ tab }: { tab: 'ips' | 'list' }) {
  const t = useTranslations('accessLogs');
  const [draft, setDraft] = useState<SearchDraft>(emptyDraft);
  const [filters, setFilters] = useState<SearchDraft>(emptyDraft);
  const [pageSize, setPageSize] = useState(20);
  const [page, setPage] = useState(0);
  const [detailSort, setDetailSort] = useState('logged_at:desc');
  const [ipSort, setIpSort] = useState('total_requests:desc');
  const [ipPageSize, setIpPageSize] = useState(20);
  const [ipPage, setIpPage] = useState(0);
  const [ipHours, setIpHours] = useState<OverviewRangeHours>(168);
  const [ipTimeMode, setIpTimeMode] = useState<IpTabTimeMode>('preset');
  const [ipCustomSince, setIpCustomSince] = useState('');
  const [ipCustomUntil, setIpCustomUntil] = useState('');
  const detailSortState = parseSortValue(detailSort);
  const ipSortState = parseSortValue(ipSort);
  const ipTimeParams = buildIpSummaryTimeParams({
    timeMode: ipTimeMode,
    hours: ipHours,
    customSince: ipCustomSince,
    customUntil: ipCustomUntil,
  });
  const ipQueryEnabled = tab === 'ips' && ipTimeParams != null;

  const listQuery = useQuery({
    queryKey: [
      'openflare',
      'access-logs',
      'list',
      filters,
      page,
      pageSize,
      detailSort,
    ],
    queryFn: () =>
      AccessLogService.list({
        node_id: filters.nodeId || undefined,
        remote_addr: filters.remoteAddr || undefined,
        host: filters.host || undefined,
        path: filters.path || undefined,
        status_code: filters.statusCode
          ? Number.parseInt(filters.statusCode, 10)
          : undefined,
        since: filters.since || undefined,
        until: filters.until || undefined,
        p: page,
        page_size: pageSize,
        sort_by: detailSortState.sortBy,
        sort_order: detailSortState.sortOrder,
      }),
    enabled: tab === 'list',
  });

  const ipQuery = useQuery({
    queryKey: [
      'openflare',
      'access-logs',
      'ip-summary',
      ipTimeParams,
      ipPage,
      ipPageSize,
      ipSort,
    ],
    queryFn: () =>
      AccessLogService.listIPSummaries({
        ...(ipTimeParams as NonNullable<typeof ipTimeParams>),
        p: ipPage,
        page_size: ipPageSize,
        sort_by: ipSortState.sortBy,
        sort_order: ipSortState.sortOrder,
      }),
    enabled: ipQueryEnabled,
  });

  const handleSearch = useCallback(() => {
    setFilters({
      nodeId: draft.nodeId.trim(),
      remoteAddr: draft.remoteAddr.trim(),
      host: draft.host.trim(),
      path: draft.path.trim(),
      statusCode: draft.statusCode.trim(),
      since: draft.since.trim(),
      until: draft.until.trim(),
    });
    setPage(0);
  }, [draft]);

  const handleReset = () => {
    setDraft(emptyDraft);
    setFilters(emptyDraft);
    setPage(0);
  };

  useEffect(() => {
    setPage(0);
  }, [tab, pageSize]);

  useEffect(() => {
    setIpPage(0);
  }, [
    tab,
    ipPageSize,
    ipHours,
    ipTimeMode,
    ipCustomSince,
    ipCustomUntil,
    ipSort,
  ]);

  const activeQuery = tab === 'ips' ? ipQuery : listQuery;

  return (
    <PageContainer>
      <AccessLogHeader
        title={t(tab === 'ips' ? 'tabIps' : 'tabList')}
        refreshing={activeQuery.isFetching}
        onRefresh={() => void activeQuery.refetch()}
      >
        <Button variant='outline' size='sm' asChild>
          <Link
            href={
              tab === 'ips' ? '/access-logs?tab=list' : '/access-logs?tab=ips'
            }
          >
            {t(tab === 'ips' ? 'tabList' : 'tabIps')}
          </Link>
        </Button>
      </AccessLogHeader>
      {tab === 'ips' ? (
        <IpTab
          data={ipQuery.data}
          loading={ipQueryEnabled && ipQuery.isLoading}
          error={ipQuery.error instanceof Error ? ipQuery.error : null}
          page={ipPage}
          pageSize={ipPageSize}
          sort={ipSort}
          hours={ipHours}
          timeMode={ipTimeMode}
          customSince={ipCustomSince}
          customUntil={ipCustomUntil}
          onHoursChange={(next) => {
            setIpTimeMode('preset');
            setIpHours(next);
          }}
          onTimeModeChange={(mode) => {
            setIpTimeMode(mode);
            if (
              mode === 'custom' &&
              (!ipCustomSince.trim() || !ipCustomUntil.trim())
            ) {
              const range = defaultLocalRangeForHours(ipHours);
              setIpCustomSince(range.since);
              setIpCustomUntil(range.until);
            }
          }}
          onApplyCustomRange={(since, until) => {
            setIpCustomSince(since);
            setIpCustomUntil(until);
            setIpTimeMode('custom');
            setIpPage(0);
          }}
          onPageSizeChange={setIpPageSize}
          onSortChange={setIpSort}
          onRetry={() => void ipQuery.refetch()}
          onPrevPage={() => setIpPage((p) => Math.max(0, p - 1))}
          onNextPage={() => setIpPage((p) => p + 1)}
          isFetching={ipQuery.isFetching}
        />
      ) : (
        <div className='space-y-4'>
          <div className='rounded-lg border border-dashed bg-background p-4'>
            <AccessLogFilters
              draft={draft}
              pageSize={pageSize}
              onDraftChange={setDraft}
              onPageSizeChange={setPageSize}
              onSearch={handleSearch}
              onReset={handleReset}
            />
          </div>
          <DetailTab
            data={listQuery.data}
            loading={listQuery.isLoading}
            error={listQuery.error instanceof Error ? listQuery.error : null}
            page={page}
            detailSort={detailSort}
            onDetailSortChange={setDetailSort}
            onRetry={() => void listQuery.refetch()}
            onPrevPage={() => setPage((p) => Math.max(0, p - 1))}
            onNextPage={() => setPage((p) => p + 1)}
            isFetching={listQuery.isFetching}
          />
        </div>
      )}
    </PageContainer>
  );
}

export default function AccessLogsPage() {
  const t = useTranslations('accessLogs');
  return (
    <Suspense
      fallback={
        <LoadingStateWithBorder
          title={t('loadingTitle')}
          description={t('loadingDesc')}
        />
      }
    >
      <AccessLogsPageContent />
    </Suspense>
  );
}
