'use client';

import { replaceEqualDeep } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useEffect, useState } from 'react';

import { ErrorInline, LoadingStateWithBorder } from '@/components/common';
import {
  type DashboardOverview,
  type DashboardPressure,
  DashboardService,
} from '@/lib/services/openflare';

import { OverviewHostFilter } from './access-logs/components/overview-toolbar';
import type { DashboardRangeHours } from './components/dashboard/dashboard-utils';
import {
  OperatingSystemDistributionChart,
  StatusCodeDistributionChart,
  TopBrowserDistributionChart,
  TopDomainChart,
  TopPathDistributionChart,
  TopUserAgentDistributionChart,
} from './components/dashboard/distribution-rank-charts';
import { NodeHealthTable } from './components/dashboard/node-health-table';
import { RatePressureChart } from './components/dashboard/rate-pressure-chart';
import { RateRankCards } from './components/dashboard/rate-rank-cards';
import { TrafficCapacityTrendChart } from './components/dashboard/traffic-capacity-trend-chart';
import { TrafficTrendChart } from './components/dashboard/traffic-trend-chart';
import { WorldStage } from './components/dashboard/world-stage';

export default function OpenFlareDashboardPage() {
  const t = useTranslations('dashboard');
  const [hours, setHours] = useState<DashboardRangeHours>(24);
  const [hosts, setHosts] = useState<string[]>([]);
  const [overview, setOverview] = useState<DashboardOverview>();
  const [overviewHours, setOverviewHours] = useState<DashboardRangeHours>(24);
  const [overviewFailed, setOverviewFailed] = useState(false);
  const [pressureState, setPressureState] = useState<{
    filters: string;
    data?: DashboardPressure;
    failed?: boolean;
  }>();
  const [streamVersion, setStreamVersion] = useState(0);
  const filters = JSON.stringify([hours, hosts]);

  useEffect(() => {
    let unsubscribe: (() => void) | undefined;
    const syncVisibility = () => {
      if (document.hidden) {
        unsubscribe?.();
        unsubscribe = undefined;
      } else {
        unsubscribe ??= DashboardService.subscribeOverview(hours, hosts, {
          onOverview: (data) => {
            setOverview((previous) => replaceEqualDeep(previous, data));
            setOverviewHours(hours);
            setOverviewFailed(false);
          },
          onPressure: (data) => setPressureState({ filters, data }),
          onError: (section, reconnecting) => {
            if (section !== 'pressure') setOverviewFailed(true);
            if (section !== 'overview') {
              setPressureState((previous) => {
                const data =
                  previous?.filters === filters ? previous.data : undefined;
                return { filters, data, failed: !(data && reconnecting) };
              });
            }
          },
        });
      }
    };
    syncVisibility();
    document.addEventListener('visibilitychange', syncVisibility);
    return () => {
      document.removeEventListener('visibilitychange', syncVisibility);
      unsubscribe?.();
    };
  }, [filters, hours, hosts, streamVersion]);

  const retry = () => {
    setOverviewFailed(false);
    setPressureState((previous) =>
      previous?.data ? { ...previous, failed: false } : undefined,
    );
    setStreamVersion((version) => version + 1);
  };

  const pressure =
    pressureState?.filters === filters ? pressureState : undefined;
  const pressureLoading = !pressure?.data && !pressure?.failed;
  const pressureError = pressure?.failed ? new Error(t('requestFailed')) : null;
  const rangeLoading =
    Boolean(overview) && overviewHours !== hours && !overviewFailed;

  return (
    <div className='flex w-full flex-col gap-6 py-6 px-1'>
      {!overview ? (
        overviewFailed ? (
          <ErrorInline
            message={t('loadFailed', { error: t('requestFailed') })}
            onRetry={retry}
          />
        ) : (
          <LoadingStateWithBorder
            title={t('loadingTitle')}
            description={t('loadingDesc')}
          />
        )
      ) : (
        <>
          {overviewFailed ? (
            <ErrorInline
              message={t('loadFailed', { error: t('requestFailed') })}
              onRetry={retry}
            />
          ) : null}
          <WorldStage
            traffic={overview.traffic}
            nodes={overview.nodes}
            sourceCountries={overview.distributions.source_countries}
            countryLatencies={overview.country_latencies}
            hours={overviewHours}
            selectedHours={hours}
            rangeLoading={rangeLoading}
            onHoursChange={setHours}
          />

          <TrafficTrendChart
            points={overview.trends.traffic_24h}
            hours={overviewHours}
            metricStyle
          />

          <section className='flex flex-col gap-4'>
            <RatePressureChart
              data={pressure?.data}
              hours={hours}
              loading={pressureLoading}
              error={pressureError}
              onRetry={retry}
              toolbar={
                <OverviewHostFilter hosts={hosts} onHostsChange={setHosts} />
              }
            />

            <RateRankCards
              data={pressure?.data}
              loading={pressureLoading}
              error={pressureError}
              hours={hours}
            />
          </section>

          <div className='grid gap-6 lg:grid-cols-2'>
            <StatusCodeDistributionChart
              items={overview.distributions.status_codes}
              hours={overviewHours}
            />
            <OperatingSystemDistributionChart
              items={overview.distributions.top_operating_systems}
              hours={overviewHours}
            />
          </div>

          <div className='grid gap-6 lg:grid-cols-2'>
            <TopDomainChart items={overview.distributions.top_domains} />
            <TopPathDistributionChart
              items={overview.distributions.top_paths}
              hours={overviewHours}
            />
            <TopBrowserDistributionChart
              items={overview.distributions.top_browsers}
              hours={overviewHours}
            />
            <TopUserAgentDistributionChart
              items={overview.distributions.top_user_agents}
              hours={overviewHours}
            />
          </div>

          <TrafficCapacityTrendChart
            networkPoints={overview.trends.network_24h}
            capacityPoints={overview.trends.capacity_24h}
            hours={overviewHours}
          />

          <NodeHealthTable nodes={overview.nodes} />
        </>
      )}
    </div>
  );
}
