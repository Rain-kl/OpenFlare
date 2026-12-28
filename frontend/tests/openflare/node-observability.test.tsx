import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { NodeObservabilityPageClient } from '@/app/(main)/nodes/observability/page-client';
import {
  type NodeFleetObservability,
  type NodeObservability,
  NodeService,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

vi.mock('echarts-for-react', () => ({
  default: () => <div data-testid='mock-echarts' />,
}));

function renderPage() {
  return render(
    <NextIntlClientProvider locale='zh-CN' messages={zhCN} timeZone='UTC'>
      <NodeObservabilityPageClient />
    </NextIntlClientProvider>,
  );
}

const sampleFleet: NodeFleetObservability = {
  generated_at: '2026-12-22T00:30:00Z',
  range: '24h',
  bucket_seconds: 3600,
  available_geos: ['Hong Kong', 'Frankfurt'],
  thresholds: {
    cpu_warning_pct: 75,
    cpu_critical_pct: 90,
    memory_warning_pct: 75,
    memory_critical_pct: 90,
    storage_warning_pct: 75,
    storage_critical_pct: 90,
    success_rate_slo_pct: 99.5,
    latency_warning_ms: 250,
  },
  summary: {
    total_nodes: 2,
    online_nodes: 2,
    offline_nodes: 0,
    pending_nodes: 0,
    quarantined_nodes: 0,
    anomaly_nodes: 1,
    critical_nodes: 1,
    warning_nodes: 0,
    resource_anomaly_nodes: 1,
    high_cpu_nodes: 0,
    high_memory_nodes: 1,
    high_storage_nodes: 0,
    uptime_percent: 99.5,
    success_rate_percent: 99.1,
    total_requests: 12000,
    status_4xx_count: 140,
    status_5xx_count: 108,
    current_rps: 420,
    peak_rps: 680,
    avg_request_time_ms: 42.5,
    p95_request_time_ms: 118.0,
    avg_tcp_rtt_ms: 12.2,
    p95_tcp_rtt_ms: 24.5,
    avg_origin_tcp_rtt_ms: 8.4,
    p95_origin_tcp_rtt_ms: 16.0,
    avg_cpu_percent: 48.0,
    avg_memory_percent: 72.0,
    avg_storage_percent: 40.0,
    peak_cpu_node: 'hk-edge-02',
    peak_cpu_percent: 58.2,
    peak_memory_node: 'hk-edge-02',
    peak_memory_percent: 93.4,
    peak_storage_node: 'fra-edge-01',
    peak_storage_percent: 46.1,
  },
  trends: [
    {
      bucket_started_at: '2026-12-21T23:00:00Z',
      request_count: 6000,
      rps: 210,
      status_4xx_count: 60,
      status_5xx_count: 48,
      success_rate_percent: 99.2,
      error_5xx_percent: 0.8,
      error_4xx_percent: 1.0,
      avg_request_time_ms: 40.1,
      p95_request_time_ms: 110.2,
      avg_tcp_rtt_ms: 12.0,
      p95_tcp_rtt_ms: 23.0,
      avg_origin_tcp_rtt_ms: 8.1,
      p95_origin_tcp_rtt_ms: 15.2,
      avg_cpu_percent: 46.5,
      avg_memory_percent: 70.1,
      avg_storage_percent: 39.8,
      online_nodes: 2,
      tracked_nodes: 2,
      has_warning: true,
      has_offline: false,
    },
    {
      bucket_started_at: '2026-12-22T00:00:00Z',
      request_count: 6000,
      rps: 420,
      status_4xx_count: 80,
      status_5xx_count: 60,
      success_rate_percent: 99.0,
      error_5xx_percent: 1.0,
      error_4xx_percent: 1.3,
      avg_request_time_ms: 44.9,
      p95_request_time_ms: 125.8,
      avg_tcp_rtt_ms: 12.4,
      p95_tcp_rtt_ms: 25.0,
      avg_origin_tcp_rtt_ms: 8.7,
      p95_origin_tcp_rtt_ms: 16.8,
      avg_cpu_percent: 49.5,
      avg_memory_percent: 73.9,
      avg_storage_percent: 40.2,
      online_nodes: 2,
      tracked_nodes: 2,
      has_warning: true,
      has_offline: false,
    },
  ],
  nodes: [
    {
      id: 2,
      node_id: 'edge-hkg-02',
      name: 'hk-edge-02',
      ip: '103.241.18.42',
      geo_name: 'Hong Kong',
      current_version: 'v1.4.8',
      status: 'online',
      edge_status: 'unhealthy',
      health_state: 'critical',
      last_seen_at: '__OPENFLARE_WS_CONNECTED__',
      active_alert_count: 1,
      critical_alert_count: 1,
      warning_alert_count: 0,
      uptime_percent: 100.0,
      uptime_segments: ['online', 'warning'],
      uptime_traffic: [
        { request_count: 100, status_5xx_count: 80 },
        { request_count: 6900, status_5xx_count: 10 },
      ],
      request_count: 7000,
      status_4xx_count: 80,
      status_5xx_count: 90,
      success_rate_percent: 98.71,
      current_rps: 280,
      rps_sparkline: [120, 280],
      avg_request_time_ms: 68.4,
      p95_request_time_ms: 192.0,
      avg_tcp_rtt_ms: 15.1,
      p95_tcp_rtt_ms: 29.0,
      avg_origin_tcp_rtt_ms: 10.5,
      p95_origin_tcp_rtt_ms: 19.0,
      cpu_usage_percent: 58.2,
      memory_usage_percent: 93.4,
      storage_usage_percent: 40.2,
      net_in: 102400,
      net_out: 204800,
      tcp_connections: 420,
      udp_connections: 18,
      edge_connections: 390,
      issue_tags: ['memory_critical', 'error_rate_critical'],
      tags: [],
    },
    {
      id: 5,
      node_id: 'edge-fra-01',
      name: 'fra-edge-01',
      ip: '192.0.2.91',
      geo_name: 'Frankfurt',
      current_version: 'v1.4.8',
      status: 'online',
      edge_status: 'healthy',
      health_state: 'healthy',
      last_seen_at: '__OPENFLARE_WS_CONNECTED__',
      active_alert_count: 0,
      critical_alert_count: 0,
      warning_alert_count: 0,
      uptime_percent: 50.0,
      uptime_segments: ['online', 'offline'],
      uptime_traffic: [
        { request_count: 3000, status_5xx_count: 17 },
        { request_count: 2000, status_5xx_count: 1 },
      ],
      request_count: 5000,
      status_4xx_count: 60,
      status_5xx_count: 18,
      success_rate_percent: 99.64,
      current_rps: 140,
      rps_sparkline: [90, 140],
      avg_request_time_ms: 28.1,
      p95_request_time_ms: 72.0,
      avg_tcp_rtt_ms: 9.8,
      p95_tcp_rtt_ms: 19.0,
      avg_origin_tcp_rtt_ms: null,
      p95_origin_tcp_rtt_ms: null,
      cpu_usage_percent: 37.8,
      memory_usage_percent: 50.6,
      storage_usage_percent: 46.1,
      net_in: 51200,
      net_out: 96000,
      tcp_connections: 210,
      udp_connections: 10,
      edge_connections: 195,
      issue_tags: [],
      tags: [],
    },
  ],
};

const sampleNodeDetail: NodeObservability = {
  node_id: 'edge-hkg-02',
  profile: null,
  metric_snapshots: [],
  health_events: [
    {
      event_type: 'update_rolled_back',
      severity: 'warning',
      status: 'active',
      message: 'trial failed',
      metadata_json: JSON.stringify({
        target_version: '1.3.3-canary.473',
        running_version: '1.3.3-canary.469',
      }),
      first_triggered_at: '2026-12-22T00:00:00Z',
      last_triggered_at: '2026-12-22T00:20:00Z',
      reported_at: '2026-12-22T00:20:00Z',
    },
    {
      event_type: 'cpu_spike',
      severity: 'warning',
      status: 'resolved',
      message: 'recovered spike',
      first_triggered_at: '2026-12-21T22:00:00Z',
      last_triggered_at: '2026-12-21T22:10:00Z',
      reported_at: '2026-12-21T22:15:00Z',
      resolved_at: '2026-12-21T22:15:00Z',
    },
  ],
};

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe('NodeObservabilityPageClient (SSE)', () => {
  it('subscribes via SSE, renders pushed KPIs/table, filters anomalies, and opens live node sheet', async () => {
    const fleetHandlers: Array<{
      onData: (d: NodeFleetObservability) => void;
      onError: (reconnecting?: boolean) => void;
    }> = [];
    const closeFleet = vi.fn();
    const closeNode = vi.fn();

    const subFleet = vi
      .spyOn(NodeService, 'subscribeFleetObservability')
      .mockImplementation((_range, _geo, handlers) => {
        fleetHandlers.push(handlers);
        return closeFleet;
      });
    const subNode = vi
      .spyOn(NodeService, 'subscribeNodeObservability')
      .mockImplementation((_id, _opts, handlers) => {
        handlers.onData(sampleNodeDetail);
        return closeNode;
      });

    renderPage();
    expect(screen.getByTestId('fleet-loading-state')).toBeTruthy();
    expect(subFleet).toHaveBeenCalledWith('24h', '', expect.any(Object));

    act(() => {
      fleetHandlers[0].onData(sampleFleet);
    });

    expect(screen.getByTestId('kpi-uptime-value').textContent).toBe('99.50%');
    expect(screen.getByTestId('kpi-success-value').textContent).toBe('99.10%');
    expect(screen.getByTestId('kpi-rps-value').textContent).toBe('420');
    expect(screen.getByTestId('kpi-latency-value').textContent).toContain(
      '12.2',
    );
    expect(screen.getByTestId('fleet-node-row-2').textContent).toContain(
      '15.1 ms',
    );
    expect(screen.getByTestId('fleet-node-row-2').textContent).toContain(
      '10.5 ms',
    );
    expect(screen.getByTestId('fleet-anomaly-banner')).toBeTruthy();
    expect(screen.getByTestId('fleet-node-row-2')).toBeTruthy();
    expect(screen.getByTestId('fleet-node-row-5')).toBeTruthy();
    expect(screen.getByTestId('fleet-node-row-2').textContent).not.toContain(
      'edge-hkg-02',
    );
    expect(screen.queryByTestId('stream-freshness')).toBeNull();
    expect(screen.getByTestId('stream-status-dot')).toBeTruthy();

    const first = within(screen.getByTestId('fleet-node-row-2')).getByTestId(
      'uptime-strip',
    );
    const second = within(screen.getByTestId('fleet-node-row-5')).getByTestId(
      'uptime-strip',
    );
    const bars = (strip: HTMLElement) =>
      Array.from(strip.children, (slot) => slot.firstElementChild?.className);
    expect(bars(first)).toEqual([
      expect.stringContaining('bg-destructive'),
      expect.stringContaining('bg-success'),
    ]);
    expect(bars(second)).toEqual([
      expect.stringContaining('bg-warning'),
      expect.stringContaining('bg-muted-foreground'),
    ]);
    fireEvent.focus(first);
    fireEvent.keyDown(first, { key: 'ArrowLeft' });
    const detail = await screen.findByTestId('uptime-detail');
    expect(detail.textContent).toContain('80.00%');
    expect(detail.textContent).toContain('80/100');
    fireEvent.keyDown(first, { key: 'ArrowRight' });
    expect(detail.textContent).toContain('0.14%');
    fireEvent.blur(first);

    // Clicking resource alert KPI shortcut filters to only hk-edge-02
    fireEvent.click(screen.getByTestId('kpi-resource-shortcut'));
    expect(screen.getByTestId('fleet-node-row-2')).toBeTruthy();
    expect(screen.queryByTestId('fleet-node-row-5')).toBeNull();

    // Search miss renders empty filtered state
    fireEvent.change(screen.getByTestId('fleet-search-input'), {
      target: { value: 'does-not-exist' },
    });
    expect(screen.getByTestId('fleet-filter-empty')).toBeTruthy();

    // Switch back to all via filter pill and clear search
    fireEvent.change(screen.getByTestId('fleet-search-input'), {
      target: { value: '' },
    });
    fireEvent.click(screen.getByTestId('fleet-filter-all'));
    expect(screen.getByTestId('fleet-node-row-5')).toBeTruthy();

    // Clicking row opens slide-over sheet backed by SSE
    const table5xxLink = screen.getByTestId('fleet-node-5xx-link-2');
    const table5xxUrl = new URL(
      table5xxLink.getAttribute('href') ?? '',
      'http://localhost',
    );
    expect(table5xxUrl.pathname).toBe('/access-logs');
    expect(table5xxUrl.searchParams.get('node_id')).toBe('edge-hkg-02');
    expect(table5xxUrl.searchParams.get('status_class')).toBe('5xx');
    expect(table5xxUrl.searchParams.get('since')).toBe(
      '2026-12-21T00:30:00.000Z',
    );
    expect(table5xxUrl.searchParams.get('until')).toBe(
      '2026-12-22T00:30:00.000Z',
    );

    fireEvent.click(screen.getByTestId('fleet-node-row-2'));
    const sheet = screen.getByTestId('node-observe-sheet');
    expect(sheet).toBeTruthy();
    expect(subNode).toHaveBeenCalledWith(
      2,
      expect.objectContaining({ hours: 24 }),
      expect.any(Object),
    );
    expect(sheet.querySelector('a[href="/nodes/ping"]')).toBeNull();
    const sheet5xxLink = within(sheet).getByTestId(
      'node-observe-5xx-logs-link',
    );
    const sheet5xxUrl = new URL(
      sheet5xxLink.getAttribute('href') ?? '',
      'http://localhost',
    );
    expect(sheet5xxUrl.pathname).toBe('/access-logs');
    expect(sheet5xxUrl.searchParams.get('node_id')).toBe('edge-hkg-02');
    expect(sheet5xxUrl.searchParams.get('status_class')).toBe('5xx');
    expect(sheet5xxUrl.searchParams.get('since')).toBe(
      '2026-12-21T00:30:00.000Z',
    );
    expect(sheet5xxUrl.searchParams.get('until')).toBe(
      '2026-12-22T00:30:00.000Z',
    );
    expect(sheet.textContent).toContain(
      zhCN.nodeObservability.sheet.alertsTitle.replace('{count}', '1'),
    );
    expect(sheet.textContent).toContain(zhCN.nodes.obs.updateRolledBack);
    expect(sheet.textContent).toContain('1.3.3-canary.473');
    expect(sheet.textContent).toContain('1.3.3-canary.469');
    expect(sheet.textContent).not.toContain('cpu_spike');
    const manageEventsLink = within(sheet).getByTestId(
      'node-observe-manage-events-link',
    );
    expect(manageEventsLink.getAttribute('href')).toBe(
      '/nodes/detail?id=2&tab=proxy#health-events',
    );
    expect(manageEventsLink.textContent).toContain('2');

    // Pausing live stream closes the fleet SSE connection
    fireEvent.click(screen.getByTestId('fleet-live-switch'));
    expect(closeFleet).toHaveBeenCalled();
  });

  it('shows error state when SSE fails before first payload and retries on click', () => {
    const handlersList: Array<{
      onData: (d: NodeFleetObservability) => void;
      onError: (reconnecting?: boolean) => void;
    }> = [];
    const subFleet = vi
      .spyOn(NodeService, 'subscribeFleetObservability')
      .mockImplementation((_range, _geo, handlers) => {
        handlersList.push(handlers);
        return vi.fn();
      });

    renderPage();
    act(() => {
      handlersList[0].onError(false);
    });
    expect(screen.getByTestId('fleet-error-state')).toBeTruthy();

    fireEvent.click(screen.getByTestId('fleet-refresh-btn'));
    expect(subFleet).toHaveBeenCalledTimes(2);
  });
});
