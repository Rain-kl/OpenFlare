import { OpenFlareBaseService } from './base.service';
import type {
  CompactDistributionItem,
  DashboardOverview,
  DashboardOverviewCompact,
  DashboardPressure,
  DashboardPressureCompact,
  DashboardStreamHandlers,
} from './types';

function decodeDistribution(items: CompactDistributionItem[]) {
  return items.map(([key, value]) => ({ key, value }));
}

function decodeOverview(data: string): DashboardOverview {
  const {
    traffic,
    distributions,
    country_latencies,
    traffic_24h,
    capacity_24h,
    network_24h,
    nodes,
  } = JSON.parse(data) as DashboardOverviewCompact;
  return {
    traffic,
    distributions: {
      source_countries: decodeDistribution(distributions.source_countries),
      status_codes: decodeDistribution(distributions.status_codes),
      top_domains: decodeDistribution(distributions.top_domains),
      top_paths: decodeDistribution(distributions.top_paths ?? []),
      device_types: decodeDistribution(distributions.device_types ?? []),
      top_browsers: decodeDistribution(distributions.top_browsers ?? []),
      top_operating_systems: decodeDistribution(
        distributions.top_operating_systems ?? [],
      ),
      top_user_agents: decodeDistribution(distributions.top_user_agents ?? []),
    },
    country_latencies: country_latencies.map(
      ([region, request_count, avg_request_time_ms, avg_tcp_rtt_ms]) => ({
        region,
        request_count,
        avg_request_time_ms,
        avg_tcp_rtt_ms,
      }),
    ),
    trends: {
      traffic_24h: traffic_24h.map(
        ([
          bucket_started_at,
          request_count,
          error_count,
          unique_visitor_count,
          status_2xx_count,
          status_4xx_count,
          status_5xx_count,
        ]) => ({
          bucket_started_at,
          request_count,
          error_count,
          unique_visitor_count,
          status_2xx_count,
          status_4xx_count,
          status_5xx_count,
        }),
      ),
      capacity_24h: capacity_24h.map(
        ([
          bucket_started_at,
          average_cpu_usage_percent,
          average_memory_usage_percent,
          reported_nodes,
        ]) => ({
          bucket_started_at,
          average_cpu_usage_percent,
          average_memory_usage_percent,
          reported_nodes,
        }),
      ),
      network_24h: network_24h.map(
        ([
          bucket_started_at,
          bytes_received,
          bytes_provided,
          reported_nodes,
        ]) => ({
          bucket_started_at,
          bytes_received,
          bytes_provided,
          reported_nodes,
        }),
      ),
    },
    nodes: nodes.map(
      ([
        id,
        node_id,
        name,
        geo_name,
        geo_latitude,
        geo_longitude,
        status,
        edge_status,
        current_version,
        last_seen_at,
        active_event_count,
        cpu_usage_percent,
        memory_usage_percent,
        storage_usage_percent,
        request_count,
        error_count,
        unique_visitor_count,
      ]) => ({
        id,
        node_id,
        name,
        geo_name,
        geo_latitude,
        geo_longitude,
        status,
        edge_status,
        current_version,
        last_seen_at,
        active_event_count,
        cpu_usage_percent,
        memory_usage_percent,
        storage_usage_percent,
        request_count,
        error_count,
        unique_visitor_count,
      }),
    ),
  };
}

function decodePressure(data: string): DashboardPressure {
  const pressure = JSON.parse(data) as DashboardPressureCompact;
  return {
    ...pressure,
    top_hosts: decodeDistribution(pressure.top_hosts),
    top_ips: decodeDistribution(pressure.top_ips),
  };
}

export class DashboardService extends OpenFlareBaseService {
  protected static override readonly basePath: string = '/api/v1/d/dashboard';

  static subscribeOverview(
    hours: number,
    hosts: string[],
    handlers: DashboardStreamHandlers,
  ): () => void {
    const query = new URLSearchParams({ hours: String(hours) });
    for (const host of hosts) query.append('hosts', host);
    const stream = this.openEvents(`/overview/events?${query}`);
    stream.addEventListener('overview', (event: MessageEvent<string>) => {
      try {
        handlers.onOverview(decodeOverview(event.data));
      } catch {
        handlers.onError('overview');
      }
    });
    stream.addEventListener('pressure', (event: MessageEvent<string>) => {
      try {
        handlers.onPressure(decodePressure(event.data));
      } catch {
        handlers.onError('pressure');
      }
    });
    stream.addEventListener('section-error', (event: MessageEvent<string>) => {
      if (event.data === 'overview' || event.data === 'pressure') {
        handlers.onError(event.data);
      }
    });
    stream.onerror = () =>
      handlers.onError(undefined, stream.readyState === EventSource.CONNECTING);
    return () => stream.close();
  }
}
