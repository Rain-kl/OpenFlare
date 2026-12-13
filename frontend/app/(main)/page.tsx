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

import {
  RATE_LIMIT_RANGE_OPTIONS,
  type RateLimitRangeHours,
} from './access-logs/components/access-log-utils';
import { OverviewToolbar } from './access-logs/components/overview-toolbar';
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
  const tRate = useTranslations('rateLimits');
  const [hours, setHours] = useState<RateLimitRangeHours>(24);
  const [hosts, setHosts] = useState<string[]>([]);
  const [overview, setOverview] = useState<DashboardOverview>();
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
  const rangeOptions = RATE_LIMIT_RANGE_OPTIONS.map((option) => ({
    value: option.value,
    label: tRate(option.labelKey),
  }));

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
          <WorldStage
            traffic={overview.traffic}
            nodes={overview.nodes}
            sourceCountries={overview.distributions.source_countries}
            countryLatencies={overview.country_latencies}
          />

          <TrafficTrendChart points={overview.trends.traffic_24h} metricStyle />

          <section className='flex flex-col gap-4'>
            <RatePressureChart
              data={pressure?.data}
              hours={hours}
              loading={pressureLoading}
              error={pressureError}
              onRetry={retry}
              toolbar={
                <OverviewToolbar
                  hours={hours}
                  hosts={hosts}
                  onHoursChange={(next) =>
                    setHours(next as RateLimitRangeHours)
                  }
                  onHostsChange={setHosts}
                  rangeOptions={rangeOptions}
                />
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
            />
            <OperatingSystemDistributionChart
              items={overview.distributions.top_operating_systems}
            />
          </div>

          <div className='grid gap-6 lg:grid-cols-2'>
            <TopDomainChart items={overview.distributions.top_domains} />
            <TopPathDistributionChart
              items={overview.distributions.top_paths}
            />
            <TopBrowserDistributionChart
              items={overview.distributions.top_browsers}
            />
            <TopUserAgentDistributionChart
              items={overview.distributions.top_user_agents}
            />
          </div>

          <TrafficCapacityTrendChart
            networkPoints={overview.trends.network_24h}
            capacityPoints={overview.trends.capacity_24h}
          />

          <NodeHealthTable nodes={overview.nodes} />
        </>
      )}
    </div>
  );
}
