import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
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

import { accessTone } from '@/app/(main)/network-topology/topology-display';
import { TopologyDiagnostics } from '@/app/(main)/network-topology/topology-diagnostics';
import { TopologyWorkspace } from '@/app/(main)/network-topology/topology-workspace';
import { ComputeInstanceSettingsTab } from '@/app/(main)/nodes/compute/components/compute-instance-settings-tab';
import {
  NetworkToolsService,
  type NetToolsProbeTaskState,
  type NodeItem,
  type TopologyNode,
} from '@/lib/services/openflare';
import en from '@/messages/en.json';

vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock('@/app/(main)/network-topology/topology-graph', () => ({
  TopologyGraph: () => null,
}));

vi.mock('@/app/(main)/nodes/components/install-command', () => ({
  InstallCommand: () => <div data-testid='mock-install-command' />,
}));

vi.mock('@/app/(main)/nodes/components/node-editor-dialog', () => ({
  NodeEditorDialog: () => null,
}));

function renderWithIntl(ui: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return render(
    <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
      <QueryClientProvider client={client}>{ui}</QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe('compute topology display and diagnostics', () => {
  it('maps compute access states to semantic badge tones', () => {
    expect(accessTone('verified_unix')).toBe('success');
    expect(accessTone('verified_edge_ingress')).toBe('success');
    expect(accessTone('candidate')).toBe('info');
    expect(accessTone('executor_not_ready')).toBe('warning');
    expect(accessTone('connection_failed')).toBe('destructive');
    expect(accessTone('auth_failed')).toBe('destructive');
    expect(accessTone('no_candidate_paths')).toBe('destructive');
  });

  it('names connectors from their tunnel without merging instances or exposing a raw ID as the name', async () => {
    const stream = Object.assign(new EventTarget(), { close: vi.fn() });
    vi.spyOn(NetworkToolsService, 'openTopology').mockReturnValue(
      stream as unknown as EventSource,
    );
    renderWithIntl(<TopologyWorkspace />);
    const t = en.networkTopology;
    act(() => {
      stream.dispatchEvent(
        new MessageEvent('topology', {
          data: JSON.stringify({
            captured_at: '2026-12-01T00:00:00Z',
            nodes: [
              {
                id: 'connector:alpha',
                name: 'host-alpha',
                group: 'Lab tunnel',
              },
              { id: 'connector:beta', name: 'beta', group: 'Lab tunnel' },
              { id: 'connector:gamma', name: 'gamma' },
            ].map((item) => ({ ...item, kind: 'connector', status: 'online' })),
            links: [],
          }),
        }),
      );
    });
    fireEvent.mouseDown(
      screen.getByRole('tab', { name: t.nodeTabCount.replace('{count}', '3') }),
      {
        button: 0,
      },
    );
    const table = within(await screen.findByRole('table', { name: t.list }));
    expect(table.getAllByRole('button', { name: 'Lab tunnel' })).toHaveLength(
      2,
    );
    expect(
      table.getByRole('button', { name: t.kind.connector }),
    ).toBeInTheDocument();
    expect(table.queryByRole('button', { name: 'gamma' })).toBeNull();
    fireEvent.change(screen.getByRole('textbox', { name: t.search }), {
      target: { value: 'host-alpha' },
    });
    expect(table.getAllByRole('button', { name: 'Lab tunnel' })).toHaveLength(
      1,
    );
  });

  it('keeps neighboring nodes in the link view and shows heartbeats by default', async () => {
    const stream = Object.assign(new EventTarget(), { close: vi.fn() });
    vi.spyOn(NetworkToolsService, 'openTopology').mockReturnValue(
      stream as unknown as EventSource,
    );
    renderWithIntl(<TopologyWorkspace />);
    const t = en.networkTopology;
    act(() => {
      stream.dispatchEvent(
        new MessageEvent('topology', {
          data: JSON.stringify({
            captured_at: '2026-12-01T00:00:00Z',
            nodes: [
              {
                id: 'controller',
                kind: 'controller',
                name: 'OpenFlare',
                status: 'online',
              },
              {
                id: 'edge:1',
                kind: 'edge',
                name: 'Edge Tokyo',
                status: 'online',
              },
              {
                id: 'edge:2',
                kind: 'edge',
                name: 'Edge Seoul',
                status: 'online',
              },
            ],
            links: [
              {
                id: 'mesh',
                source: 'edge:1',
                target: 'edge:2',
                protocol: 'quic',
                status: 'connected',
                rtt_ms: 19,
              },
              {
                id: 'beat',
                source: 'controller',
                target: 'edge:1',
                protocol: 'heartbeat',
                status: 'connected',
              },
            ],
          }),
        }),
      );
    });
    fireEvent.change(screen.getByRole('textbox', { name: t.search }), {
      target: { value: 'Tokyo' },
    });
    fireEvent.mouseDown(
      screen.getByRole('tab', { name: t.linkTabCount.replace('{count}', '2') }),
      {
        button: 0,
      },
    );
    const list = within(await screen.findByRole('table', { name: t.links }));
    const linkName = 'Edge Tokyo → Edge Seoul';
    expect(list.getByRole('button', { name: linkName })).toBeInTheDocument();
    expect(screen.queryByRole('switch')).toBeNull();
    expect(
      list.getByRole('button', { name: 'OpenFlare → Edge Tokyo' }),
    ).toBeInTheDocument();
    fireEvent.click(list.getByRole('button', { name: linkName }));
    const details = within(
      screen.getByRole('complementary', { name: t.inspect }),
    );
    expect(
      details.getByRole('heading', { name: linkName }),
    ).toBeInTheDocument();
    expect(details.getByText('19 ms')).toBeInTheDocument();
    fireEvent.click(
      details.getByRole('button', { name: en.runtime.ui_closeLabel }),
    );
    expect(screen.queryByRole('complementary', { name: t.inspect })).toBeNull();
  });

  it('renders diagnostic path kinds, failure classifications, and details', async () => {
    const edgeNode: TopologyNode = {
      id: 'edge:1',
      ref_id: 1,
      node_id: 'edge-1',
      kind: 'edge',
      name: 'Edge Tokyo',
      status: 'online',
    };
    const computeNode: TopologyNode = {
      id: 'compute:9',
      ref_id: 9,
      node_id: 'compute-9',
      kind: 'compute',
      name: 'Compute Worker',
      status: 'online',
      access: 'verified_unix',
    };

    const completedTask: NetToolsProbeTaskState = {
      task_id: 'probe-1',
      kind: 'compute_connectivity',
      target: 'edge:1->compute:9',
      created_at: '2026-12-01T00:00:00Z',
      expires_at: '2026-12-01T00:05:00Z',
      total_nodes: 1,
      completed_nodes: 1,
      status: 'completed',
      nodes: [
        {
          node_id: 'edge-1',
          node_name: 'Edge Tokyo',
          node_geo: 'Tokyo',
          node_asn: 0,
          status: 'completed',
          compute: [
            {
              path_kind: 'local_unix',
              outcome: 'connected',
              rtt_ms: 0.4,
              http_code: 204,
            },
            {
              path_kind: 'edge_ingress',
              outcome: 'executor_not_ready',
              diagnostic_code: 'executor_not_ready',
              http_code: 503,
              detail: 'compute executor is not ready for deployment',
            },
            {
              path_kind: 'ofc',
              outcome: 'upstream_unavailable',
              diagnostic_code: 'connection_failed',
              http_code: 502,
              detail: 'HTTP 502 (upstream_connect_failed)',
            },
          ],
        },
      ],
    };

    const diagnoseSpy = vi
      .spyOn(NetworkToolsService, 'diagnoseCompute')
      .mockResolvedValue(completedTask);

    const onMeasured = vi.fn();
    renderWithIntl(
      <TopologyDiagnostics
        target={computeNode}
        nodes={[edgeNode, computeNode]}
        onMeasured={onMeasured}
      />,
    );

    fireEvent.click(
      screen.getByRole('button', { name: en.networkTopology.probe }),
    );

    expect(
      await screen.findByText(en.networkTopology.pathKind.local_unix),
    ).toBeInTheDocument();
    expect(
      screen.getByText(en.networkTopology.pathKind.edge_ingress),
    ).toBeInTheDocument();
    expect(
      screen.getByText(en.networkTopology.pathKind.ofc),
    ).toBeInTheDocument();
    expect(
      screen.getAllByText(en.networkTopology.diagnostic.executor_not_ready)
        .length,
    ).toBeGreaterThanOrEqual(1);
    expect(
      screen.getByText(en.networkTopology.diagnostic.connection_failed),
    ).toBeInTheDocument();
    expect(
      screen.getByText('HTTP 502 (upstream_connect_failed)'),
    ).toBeInTheDocument();
    expect(diagnoseSpy).toHaveBeenCalledWith(1, 9);
    expect(onMeasured).toHaveBeenCalled();
  });

  it('displays noCandidatePaths remediation message when no paths exist', async () => {
    const edgeNode: TopologyNode = {
      id: 'edge:1',
      ref_id: 1,
      node_id: 'edge-1',
      kind: 'edge',
      name: 'Edge Seoul',
      status: 'online',
    };
    const computeNode: TopologyNode = {
      id: 'compute:5',
      ref_id: 5,
      node_id: 'compute-5',
      kind: 'compute',
      name: 'Isolated Compute',
      status: 'online',
      access: 'no_candidate_paths',
      diagnostic_code: 'no_candidate_paths',
    };

    vi.spyOn(NetworkToolsService, 'diagnoseCompute').mockResolvedValue({
      task_id: 'probe-empty',
      kind: 'compute_connectivity',
      target: 'edge:1->compute:5',
      created_at: '2026-12-01T00:00:00Z',
      expires_at: '2026-12-01T00:05:00Z',
      total_nodes: 1,
      completed_nodes: 1,
      status: 'completed',
      nodes: [
        {
          node_id: 'edge-1',
          node_name: 'Edge Seoul',
          node_geo: 'Seoul',
          node_asn: 0,
          status: 'failed',
          error: 'noCandidatePaths',
        },
      ],
    });

    renderWithIntl(
      <TopologyDiagnostics
        target={computeNode}
        nodes={[edgeNode, computeNode]}
        onMeasured={vi.fn()}
      />,
    );

    fireEvent.click(
      screen.getByRole('button', { name: en.networkTopology.probe }),
    );

    expect(
      await screen.findByText(en.networkTopology.noComputePath),
    ).toBeInTheDocument();
  });

  it('shows the compute invoke socket, host fingerprint, and execution region', () => {
    const baseNode = {
      id: 9,
      node_id: 'cmp-9',
      node_type: 'compute_node',
      name: 'Compute HTTP Node',
      ip: '198.51.100.9',
      ip_manual_override: false,
      geo_name: 'Tokyo',
      geo_manual_override: false,
      access_token: 'tok',
      auto_update_enabled: false,
      update_requested: false,
      update_channel: 'stable',
      update_tag: '',
      restart_edge_requested: false,
      version: '1.0.0',
      ext_version: 'wasmtime',
      edge_status: 'healthy',
      edge_message: '',
      status: 'online',
      current_version: '',
      last_seen_at: '2026-12-01T00:00:00Z',
      last_error: '',
      latest_apply_result: '',
      latest_apply_message: '',
      latest_apply_checksum: '',
      latest_main_config_checksum: '',
      latest_route_config_checksum: '',
      latest_support_file_count: 0,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
      compute_invoke_socket: '/run/openflare/compute-invoke.sock',
      host_fingerprint: 'abcd1234hostfp',
    } as unknown as NodeItem;

    renderWithIntl(<ComputeInstanceSettingsTab node={baseNode} />);
    expect(
      screen.getByText('/run/openflare/compute-invoke.sock'),
    ).toBeInTheDocument();
    expect(screen.getByText('abcd1234hostfp')).toBeInTheDocument();
    expect(screen.getByText(en.compute.mainRegion)).toBeInTheDocument();
  });
});
