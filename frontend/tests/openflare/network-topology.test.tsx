import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  accessTone,
  isComputeUnhealthyAccess,
} from '@/app/(main)/network-topology/topology-display';
import { TopologyDiagnostics } from '@/app/(main)/network-topology/topology-diagnostics';
import { ComputeInstanceSettingsTab } from '@/app/(main)/nodes/compute/components/compute-instance-settings-tab';
import {
  NetworkToolsService,
  type NetToolsProbeTaskState,
  type NodeItem,
  type TopologyNode,
} from '@/lib/services/openflare';
import en from '@/messages/en.json';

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
    expect(accessTone('verified_direct')).toBe('success');
    expect(accessTone('verified_relay')).toBe('success');
    expect(accessTone('candidate')).toBe('info');
    expect(accessTone('executor_not_ready')).toBe('warning');
    expect(accessTone('connection_failed')).toBe('destructive');
    expect(accessTone('auth_failed')).toBe('destructive');
    expect(accessTone('no_candidate_paths')).toBe('destructive');

    expect(isComputeUnhealthyAccess('verified_unix')).toBe(false);
    expect(isComputeUnhealthyAccess('candidate')).toBe(false);
    expect(isComputeUnhealthyAccess('connection_failed')).toBe(true);
    expect(isComputeUnhealthyAccess('auth_failed')).toBe(true);
    expect(isComputeUnhealthyAccess('executor_not_ready')).toBe(true);
    expect(isComputeUnhealthyAccess('no_candidate_paths')).toBe(true);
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
    const relayNode: TopologyNode = {
      id: 'relay:7',
      ref_id: 7,
      kind: 'relay',
      name: 'Relay JP',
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
              path_kind: 'direct',
              outcome: 'executor_not_ready',
              diagnostic_code: 'executor_not_ready',
              http_code: 503,
              detail: 'compute executor is not ready for deployment',
            },
            {
              path_kind: 'relay',
              relay_id: 7,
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
        nodes={[edgeNode, relayNode, computeNode]}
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
      screen.getByText(en.networkTopology.pathKind.direct),
    ).toBeInTheDocument();
    expect(
      screen.getByText(`Relay JP · ${en.networkTopology.pathKind.relay}`),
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

  it('shows compute invoke socket, host fingerprint, and non-blocking HTTP warning', () => {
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
      restart_openresty_requested: false,
      version: '1.0.0',
      ext_version: 'wasmtime',
      openresty_status: 'healthy',
      openresty_message: '',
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
      compute_direct_url: 'http://10.0.0.5:8443',
      compute_invoke_socket: '/run/openflare/compute-invoke.sock',
      host_fingerprint: 'abcd1234hostfp',
    } as unknown as NodeItem;

    renderWithIntl(<ComputeInstanceSettingsTab node={baseNode} />);
    expect(
      screen.getByText('/run/openflare/compute-invoke.sock'),
    ).toBeInTheDocument();
    expect(screen.getByText('abcd1234hostfp')).toBeInTheDocument();
    expect(
      screen.getByText(en.compute.directEndpointHttpWarning),
    ).toBeInTheDocument();

    cleanup();
    renderWithIntl(
      <ComputeInstanceSettingsTab
        node={{
          ...baseNode,
          compute_direct_url: 'https://compute.example.com:8443',
        }}
      />,
    );
    expect(
      screen.queryByText(en.compute.directEndpointHttpWarning),
    ).not.toBeInTheDocument();
  });
});
