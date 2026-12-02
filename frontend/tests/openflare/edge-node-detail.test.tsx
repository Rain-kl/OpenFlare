import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { EdgeNodeDetail } from '@/app/(main)/nodes/components/edge-node-detail';
import {
  NodeService,
  TunnelService,
  type NodeItem,
  type NodeObservability as NodeObservabilityData,
  type TunnelAttachmentView,
  type TunnelConnectorView,
  type TunnelView,
} from '@/lib/services/openflare';
import en from '@/messages/en.json';

let mockSearchParams = new URLSearchParams();
const mockReplace = vi.fn();
const mockPush = vi.fn();
const mockChart = vi.fn();

vi.mock('next/navigation', () => ({
  useSearchParams: () => mockSearchParams,
  usePathname: () => '/nodes/detail',
  useRouter: () => ({ replace: mockReplace, push: mockPush }),
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/services/openflare')>()),
  NodeService: {
    getObservability: vi.fn(),
    openRuntimeLogs: vi.fn(),
    updateNode: vi.fn(),
    requestForceSync: vi.fn(),
    requestEdgeRestart: vi.fn(),
    requestAgentUpdate: vi.fn(),
    unquarantine: vi.fn(),
    deleteNode: vi.fn(),
    cleanupHealthEvents: vi.fn(),
    setTunnelIngressPort: vi.fn(),
  },
  TunnelService: { getTopology: vi.fn() },
}));

vi.mock('echarts-for-react', () => ({
  default: ({ option }: { option: unknown }) => {
    mockChart(option);
    return null;
  },
}));

vi.mock('@/app/(main)/nodes/components/node-hardware-overview', () => ({
  NodeHardwareOverview: () => <div data-testid='mock-hardware' />,
}));
vi.mock('@/app/(main)/nodes/components/node-load-dashboard', () => ({
  NodeLoadDashboard: () => <div data-testid='mock-load-dashboard' />,
}));
vi.mock('@/app/(main)/nodes/components/node-ping-panel', () => ({
  NodePingPanel: () => <div data-testid='mock-ping-panel' />,
}));
vi.mock('@/app/(main)/components/dashboard/traffic-trend-chart', () => ({
  TrafficTrendChart: () => <div data-testid='mock-traffic-trend' />,
}));
vi.mock('@/app/(main)/nodes/components/network-trend-chart', () => ({
  NetworkTrendChart: () => <div data-testid='mock-network-trend' />,
}));
vi.mock('@/app/(main)/nodes/components/disk-io-trend-chart', () => ({
  DiskIOTrendChart: () => <div data-testid='mock-disk-trend' />,
}));
vi.mock('@/app/(main)/nodes/components/install-command', () => ({
  InstallCommand: () => <div data-testid='mock-install-command' />,
}));
vi.mock('@/app/(main)/nodes/components/node-security-section', () => ({
  NodeSecuritySection: () => <div data-testid='mock-security-section' />,
  NodeQuarantineDialog: () => null,
}));
vi.mock('@/app/(main)/nodes/components/agent-update-dialog', () => ({
  AgentUpdateDialog: () => null,
}));
vi.mock('@/app/(main)/nodes/components/node-editor-dialog', () => ({
  NodeEditorDialog: () => null,
}));

function makeNode(): NodeItem {
  return {
    id: 1,
    node_id: 'node-4a04009084c915cb51211f3908704867',
    name: 'US-DMIT',
    ip: '198.51.100.10',
    geo_name: 'Los Angeles',
    node_type: 'edge_node',
    status: 'online',
    openresty_status: 'healthy',
    version: '1.0.3-canary.88',
    ext_version: '2.0.0',
    current_version: 'edge-live-r34',
    latest_apply_result: 'success',
    latest_apply_at: '2026-11-25T00:30:00Z',
    last_seen_at: '0001-01-01T00:00:00Z',
    auto_update_enabled: false,
    update_requested: false,
    update_tag: '',
    restart_openresty_requested: false,
    openresty_message: '',
    last_error: '',
    ip_manual_override: false,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-25T00:30:00Z',
  } as unknown as NodeItem;
}

function makeObservability(): NodeObservabilityData {
  return {
    node_id: 'node-4a04009084c915cb51211f3908704867',
    profile: null,
    metric_snapshots: [
      {
        captured_at: '2026-11-25T00:35:00Z',
        cpu_usage_percent: 3.5,
        memory_used_bytes: 512,
        memory_total_bytes: 2048,
        storage_used_bytes: 26,
        storage_total_bytes: 100,
      },
    ],
    health_events: [],
    analytics: {
      traffic: {
        request_count: 435,
        unique_visitor_count: 72,
        error_rate_percent: 0,
      },
      health: {
        has_capacity_risk: false,
      },
      distributions: {
        status_codes: [],
        top_domains: [],
        source_countries: [{ key: 'Romania', value: 259 }],
      },
    },
    trends: {
      traffic_24h: [],
      network_24h: [],
      disk_io_24h: [],
    },
  } as unknown as NodeObservabilityData;
}

function renderDetail(
  tab: 'overview' | 'manage' | 'settings' | 'logs' | 'tunnel' = 'overview',
  overrides: Partial<NodeItem> = {},
) {
  mockSearchParams = new URLSearchParams(
    tab === 'overview' ? 'id=1' : `id=1&tab=${tab}`,
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return render(
    <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
      <QueryClientProvider client={client}>
        <EdgeNodeDetail node={{ ...makeNode(), ...overrides }} />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(NodeService.getObservability).mockResolvedValue(
    makeObservability(),
  );
});

afterEach(() => {
  cleanup();
});

describe('Edge node detail tabs', () => {
  it('shows verified links and RTT for this Edge and saves a deliberate opt-out', async () => {
    const validLink: TunnelAttachmentView = {
      id: 1,
      tunnel_id: 3,
      connector_id: 'dmit-connector',
      edge_node_id: 1,
      edge_name: 'US-DMIT',
      edge_public_id: 'dmit-edge',
      primary_link: true,
      service_name: 'ingress',
      transport: 'noise',
      state: 'active',
      rtt_ms: 32,
      active_streams: 0,
      relay_verified_at: new Date().toISOString(),
      lease_expires_at: new Date(Date.now() + 30_000).toISOString(),
      updated_at: new Date().toISOString(),
    };
    vi.mocked(TunnelService.getTopology).mockResolvedValue({
      tunnels: [
        { id: 3, name: 'DmitPro' },
        { id: 4, name: 'Backup tunnel' },
      ] as TunnelView[],
      connectors: [
        { connector_id: 'dmit-connector', hostname: 'DMIT' },
      ] as TunnelConnectorView[],
      attachments: [
        validLink,
        { ...validLink, id: 2, edge_node_id: 2, rtt_ms: 128 },
        {
          ...validLink,
          id: 3,
          lease_expires_at: '2000-01-01T00:00:00Z',
          rtt_ms: 74,
        },
        { ...validLink, id: 4, relay_verified_at: null, rtt_ms: 19 },
        { ...validLink, id: 5, tunnel_id: 4, primary_link: false, rtt_ms: 0 },
      ],
    });
    vi.mocked(NodeService.setTunnelIngressPort).mockResolvedValue(undefined);
    renderDetail('tunnel', {
      tunnel_ingress_port: 19944,
      tunnel_ingress_live_port: 19944,
    });

    const t = en.nodes.edge.tunnel;
    expect(screen.getByText(t.listening)).toBeInTheDocument();
    expect(
      await screen.findByRole('link', { name: 'DmitPro' }),
    ).toHaveAttribute('href', '/tunnels/detail?id=3');
    expect(screen.getByText('32 ms')).toBeInTheDocument();
    const links = within(screen.getByRole('table', { name: t.linkDetails }));
    const unmeasured = within(
      links.getByRole('row', { name: /Backup tunnel/ }),
    );
    expect(unmeasured.getByRole('cell', { name: '—' })).toBeInTheDocument();
    expect(mockChart).toHaveBeenCalledWith(
      expect.objectContaining({
        series: [expect.objectContaining({ data: [0, 1, 0, 0] })],
      }),
    );

    const settings = screen.getByRole('button', { name: t.settingsTitle });
    expect(
      screen.queryByRole('checkbox', { name: t.enableIngress }),
    ).toBeNull();
    fireEvent.click(settings);
    const dialog = await screen.findByRole('dialog', { name: t.settingsTitle });
    const checkbox = within(dialog).getByRole('checkbox', {
      name: t.enableIngress,
    });
    expect(checkbox).toBeChecked();
    fireEvent.change(within(dialog).getByRole('textbox', { name: t.port }), {
      target: { value: '65536' },
    });
    expect(within(dialog).getByRole('alert')).toHaveTextContent(t.portRange);
    expect(
      within(dialog).getByRole('button', { name: en.common.save }),
    ).toBeDisabled();
    fireEvent.click(checkbox);
    expect(within(dialog).getByText(t.settingsHint)).toBeInTheDocument();
    expect(NodeService.setTunnelIngressPort).not.toHaveBeenCalled();
    fireEvent.click(
      within(dialog).getByRole('button', { name: en.common.cancel }),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(settings).toHaveFocus();

    fireEvent.click(settings);
    const reopened = within(
      await screen.findByRole('dialog', { name: t.settingsTitle }),
    );
    expect(
      reopened.getByRole('checkbox', { name: t.enableIngress }),
    ).toBeChecked();
    expect(reopened.getByRole('textbox', { name: t.port })).toHaveValue(
      '19944',
    );
    fireEvent.click(reopened.getByRole('checkbox', { name: t.enableIngress }));
    fireEvent.click(reopened.getByRole('button', { name: en.common.save }));
    await waitFor(() =>
      expect(NodeService.setTunnelIngressPort).toHaveBeenCalledWith(1, 0),
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('shows host resources and ping in the overview', async () => {
    renderDetail();

    const panel = within(screen.getByRole('tabpanel'));
    expect(await panel.findByTestId('mock-hardware')).toBeInTheDocument();
    expect(panel.getByTestId('mock-load-dashboard')).toBeInTheDocument();
    expect(panel.getByTestId('mock-disk-trend')).toBeInTheDocument();
    expect(panel.getByTestId('mock-ping-panel')).toBeInTheDocument();
    expect(panel.queryByTestId('mock-network-trend')).not.toBeInTheDocument();
    expect(panel.queryByTestId('mock-install-command')).not.toBeInTheDocument();
  });

  it('opens proxy diagnostics when following an existing manage link', async () => {
    renderDetail('manage');

    expect(
      screen.getByRole('tab', { name: en.nodes.tabProxy }),
    ).toHaveAttribute('aria-selected', 'true');
    const panel = within(screen.getByRole('tabpanel'));
    expect(await panel.findByTestId('mock-traffic-trend')).toBeInTheDocument();
    expect(panel.getByTestId('mock-network-trend')).toBeInTheDocument();
    expect(panel.getByText(en.nodes.obs.structureTitle)).toBeInTheDocument();
    expect(panel.getByText(en.nodes.obs.eventsTitle)).toBeInTheDocument();
    expect(panel.queryByTestId('mock-hardware')).not.toBeInTheDocument();
  });

  it('groups installation, audit and node actions under deployment and settings', () => {
    renderDetail('settings');

    const panel = within(screen.getByRole('tabpanel'));
    expect(panel.getByTestId('mock-install-command')).toBeInTheDocument();
    expect(panel.getByTestId('mock-security-section')).toBeInTheDocument();
    expect(panel.getByText(en.nodes.edge.runtimeMessages)).toBeInTheDocument();
    const actions = within(
      panel.getByRole('region', { name: en.nodes.edge.actionsTitle }),
    );
    for (const name of [
      en.nodes.forceSync,
      en.nodes.security.quarantineAction,
      en.nodes.delete,
    ]) {
      expect(actions.getByRole('button', { name })).toBeInTheDocument();
    }
    const header = within(screen.getByRole('banner'));
    for (const name of [
      en.nodes.edit,
      en.nodes.edge.upgrade,
      en.nodes.edge.restartEdge,
    ]) {
      expect(header.getByRole('button', { name })).toBeInTheDocument();
      expect(panel.queryByRole('button', { name })).not.toBeInTheDocument();
    }
  });

  it('displays the unowned badge in the node detail header when owner_user_id is 0', () => {
    renderDetail('overview', { owner_user_id: '0' });

    const header = within(screen.getByRole('banner'));
    expect(header.getByText(en.nodes.unownedBadge)).toBeInTheDocument();
  });
});

it('opens runtime logs on demand and closes the stream when leaving the logs view', () => {
  const source = Object.assign(new EventTarget(), { close: vi.fn() });
  vi.mocked(NodeService.openRuntimeLogs).mockReturnValue(
    source as unknown as EventSource,
  );
  const { unmount } = renderDetail('logs');

  expect(screen.getByRole('tab', { name: 'Logs' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  expect(NodeService.openRuntimeLogs).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Connect to node' }));
  expect(NodeService.openRuntimeLogs).toHaveBeenCalledWith(1);
  act(() => {
    source.dispatchEvent(new MessageEvent('ready'));
    source.dispatchEvent(
      new MessageEvent('logs', {
        data: JSON.stringify({ lines: ['edge runtime event'] }),
      }),
    );
  });
  expect(screen.getByText('edge runtime event')).toBeInTheDocument();
  expect(screen.getByRole('status')).toHaveTextContent('Connected');
  unmount();
  expect(source.close).toHaveBeenCalledOnce();
});
