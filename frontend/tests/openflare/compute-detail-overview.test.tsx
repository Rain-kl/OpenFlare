import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import ComputeDetailPage from '@/app/(main)/compute/detail/page';
import {
  normalizeComputeMetricBuckets,
  resolveComputeLiveState,
  summarizeComputeMetricBuckets,
} from '@/app/(main)/compute/detail/components/compute-detail-utils';
import { TooltipProvider } from '@/components/ui/tooltip';
import {
  NodeService,
  NodeTagService,
  ProxyRouteService,
  type NodeItem,
  type ProxyRouteItem,
} from '@/lib/services/openflare';
import {
  ComputeService,
  type ComputeDeployment,
  type ComputeMetricBucket,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import en from '@/messages/en.json';

let mockSearchParams = new URLSearchParams('id=1&tab=overview');
const mockReplace = vi.fn();
const mockPush = vi.fn();
const mockChart = vi.fn();

vi.mock('next/navigation', () => ({
  useSearchParams: () => mockSearchParams,
  useRouter: () => ({ replace: mockReplace, push: mockPush }),
}));

vi.mock('echarts-for-react', () => ({
  default: ({ option }: { option: unknown }) => {
    mockChart(option);
    return <div data-testid='compute-execution-chart' />;
  },
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/services/openflare')>()),
  NodeService: {
    listNodes: vi.fn(),
  },
  NodeTagService: {
    list: vi.fn(),
  },
  ProxyRouteService: {
    list: vi.fn(),
  },
}));

vi.mock('@/lib/services/openflare/compute', async (importOriginal) => ({
  ...(await importOriginal<
    typeof import('@/lib/services/openflare/compute')
  >()),
  ComputeService: {
    getProject: vi.fn(),
    listDeployments: vi.fn(),
    getDeployment: vi.fn(),
    getMetrics: vi.fn(),
    changeRuntime: vi.fn(),
  },
}));

function makeProject(overrides: Partial<ComputeProject> = {}): ComputeProject {
  return {
    id: 1,
    name: 'edge-api',
    owner_user_id: 'u-1',
    intent_revision: 7,
    stopped: false,
    updated_at: '2026-12-03T08:00:00Z',
    targets: [
      { region_id: 0, deployment_id: 12, revision: 7 },
      { region_id: 2, deployment_id: 12, revision: 7 },
    ],
    ...overrides,
  };
}

function makeDeployment(
  overrides: Partial<ComputeDeployment> = {},
): ComputeDeployment {
  const readyUntil = new Date(Date.now() + 600_000).toISOString();
  return {
    id: 12,
    runtime: 'wasm',
    source: 'github_release',
    source_ref: 'acme/edge-api@v1.2.0',
    package_size: 262_144,
    package_sha256: 'a1b2c3d4e5f67890abcdef1234567890abcdef12',
    created_at: '2026-12-03T07:30:00Z',
    replicas: [
      {
        executor_node_id: 101,
        region_id: 0,
        ready_until: readyUntil,
        serving: true,
      },
      {
        executor_node_id: 202,
        region_id: 2,
        ready_until: readyUntil,
        serving: true,
      },
    ],
    ...overrides,
  };
}

function makeNode(overrides: Partial<NodeItem> = {}): NodeItem {
  return {
    id: 101,
    owner_user_id: 'u-1',
    node_id: 'compute-tokyo-01',
    node_type: 'compute_node',
    name: 'Tokyo-Compute-01',
    ip: '198.51.100.11',
    status: 'online',
    compute_target_executor: true,
    tags: [],
    compute_capacity: {
      runtime: 'wasm',
      architecture: 'linux/amd64',
      affinity_cores: 4,
      effective_cpu_millis: 4000,
      memory_limit_bytes: 2 * 1024 * 1024 * 1024,
      memory_available_bytes: 1024 * 1024 * 1024,
      temporary_free_bytes: 1024 * 1024 * 1024,
      invocation_slots: 64,
      free_invocation_slots: 48,
      deployment_slots: 16,
      free_deployment_slots: 12,
      benchmark: { iterations_per_second: 18420 },
    },
    ...overrides,
  } as unknown as NodeItem;
}

function makeRoute(overrides: Partial<ProxyRouteItem> = {}): ProxyRouteItem {
  return {
    id: 9,
    site_name: 'edge-api.example.com',
    enabled: true,
    enable_https: true,
    compute_project_id: 1,
    compute_region_id: 0,
    zone_domains: [
      {
        id: 31,
        domain: 'api.example.com',
      },
    ],
    ...overrides,
  } as unknown as ProxyRouteItem;
}

function renderDetail() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <NextIntlClientProvider locale='en' timeZone='UTC' messages={en}>
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <ComputeDetailPage />
        </TooltipProvider>
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('compute detail overview utilities', () => {
  it('fills missing hourly metric buckets and computes summary rates', () => {
    const raw: ComputeMetricBucket[] = [
      {
        bucket_epoch: 1_700_000_000,
        executions: 80,
        failures: 2,
        cancelled: 1,
        cpu_micros: 160_000,
        elapsed_micros: 400_000,
      },
      {
        bucket_epoch: 1_700_007_200,
        executions: 20,
        failures: 3,
        cancelled: 0,
        cpu_micros: 40_000,
        elapsed_micros: 100_000,
      },
    ];
    const rows = normalizeComputeMetricBuckets(raw, 24);
    expect(rows).toHaveLength(3);
    expect(rows[1].executions).toBe(0);

    const summary = summarizeComputeMetricBuckets(rows);
    expect(summary.calls).toBe(100);
    expect(summary.errors).toBe(5);
    expect(summary.errorRate).toBeCloseTo(5);
    expect(summary.meanCpuMs).toBeCloseTo(2);
    expect(summary.meanElapsedMs).toBeCloseTo(5);
  });

  it('resolves live operational state across stopped, unpublished, healthy, and rolling states', () => {
    expect(
      resolveComputeLiveState({
        project: makeProject({ stopped: true }),
        regions: [],
        loading: false,
      }).key,
    ).toBe('stopped');

    expect(
      resolveComputeLiveState({
        project: makeProject({ targets: [] }),
        regions: [],
        loading: false,
      }).key,
    ).toBe('unpublished');

    expect(
      resolveComputeLiveState({
        project: makeProject(),
        regions: [
          {
            target: { region_id: 0, deployment_id: 12, revision: 7 },
            rows: [
              {
                nodeId: 101,
                ready: true,
                offline: false,
                unavailable: false,
              },
            ],
            ready: 1,
            total: 1,
            hasTarget: true,
          },
        ],
        loading: false,
      }).key,
    ).toBe('healthy');
  });
});

describe('ComputeDetailPage overview workspace', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockSearchParams = new URLSearchParams('id=1&tab=overview');
    vi.mocked(NodeTagService.list).mockResolvedValue([
      { id: 2, name: 'EU-Frankfurt', kind: 'region' } as never,
    ]);
  });

  afterEach(() => {
    cleanup();
  });

  it('renders telemetry rail, active deployment snapshot, endpoints, chart, and region filter for a live app', async () => {
    const project = makeProject();
    vi.mocked(ComputeService.getProject).mockResolvedValue(project);
    vi.mocked(ComputeService.listDeployments).mockResolvedValue([
      makeDeployment(),
    ]);
    vi.mocked(ComputeService.getMetrics).mockResolvedValue([
      {
        bucket_epoch: 1_700_000_000,
        executions: 1250,
        failures: 5,
        cancelled: 0,
        cpu_micros: 3_750_000,
        elapsed_micros: 12_500_000,
      },
    ]);
    vi.mocked(ProxyRouteService.list).mockResolvedValue([makeRoute()]);
    vi.mocked(NodeService.listNodes).mockResolvedValue([
      makeNode(),
      makeNode({
        id: 202,
        node_id: 'compute-fra-01',
        name: 'Frankfurt-Compute-01',
        ip: '198.51.100.22',
        tags: [{ tag_id: 2, name: 'EU-Frankfurt', kind: 'region' }] as never,
      }),
    ]);

    renderDetail();

    expect(
      await screen.findByRole('heading', { level: 1, name: 'edge-api' }),
    ).toBeTruthy();

    await waitFor(() => {
      expect(screen.getByText('Running')).toBeTruthy();
      expect(screen.getByText('2 / 2')).toBeTruthy();
      expect(screen.getByText('1,250')).toBeTruthy();
      expect(screen.getByTestId('compute-execution-chart')).toBeTruthy();
    });

    expect(screen.getByText('Active deployment')).toBeTruthy();
    expect(screen.getByText('a1b2c3d4e5f6')).toBeTruthy();
    expect(screen.getAllByText('api.example.com').length).toBeGreaterThan(0);
    expect(screen.getByText('Tokyo-Compute-01')).toBeTruthy();
    expect(screen.getByText('Frankfurt-Compute-01')).toBeTruthy();
    expect(
      screen.queryByRole('button', { name: /Deployment target settings/i }),
    ).toBeNull();

    const regionGroup = screen.getByRole('group', {
      name: 'Execution region',
    });
    const euFilter = within(regionGroup).getByRole('button', {
      name: /EU-Frankfurt/i,
    });
    fireEvent.click(euFilter);
    expect(screen.queryByText('Tokyo-Compute-01')).toBeNull();
    expect(screen.getByText('Frankfurt-Compute-01')).toBeTruthy();
  });

  it('keeps deployment target settings exclusively in the settings tab', async () => {
    const project = makeProject();
    vi.mocked(ComputeService.getProject).mockResolvedValue(project);
    vi.mocked(ComputeService.listDeployments).mockResolvedValue([
      makeDeployment(),
    ]);
    vi.mocked(ProxyRouteService.list).mockResolvedValue([]);
    vi.mocked(NodeService.listNodes).mockResolvedValue([]);

    mockSearchParams = new URLSearchParams('id=1&tab=deployments');
    renderDetail();

    expect(await screen.findByText('Deployment history')).toBeTruthy();
    await waitFor(() => {
      expect(screen.getByText('Primary region · EU-Frankfurt')).toBeTruthy();
    });
    expect(screen.queryByText('Current deployment targets')).toBeNull();
    expect(
      screen.queryByRole('button', { name: /Deployment target settings/i }),
    ).toBeNull();
    expect(screen.getByRole('button', { name: 'Deploy' })).toBeTruthy();

    cleanup();
    mockSearchParams = new URLSearchParams('id=1&tab=settings');
    renderDetail();

    expect(await screen.findByText('Current deployment targets')).toBeTruthy();
    expect(
      screen.getAllByRole('button', { name: 'Deployment target settings' }),
    ).toHaveLength(2);
  });

  it('renders guided deployment checklist for unpublished apps with direct deploy CTA', async () => {
    const project = makeProject({ targets: [] });
    vi.mocked(ComputeService.getProject).mockResolvedValue(project);
    vi.mocked(ComputeService.listDeployments).mockResolvedValue([
      makeDeployment({ id: 5, replicas: [] }),
    ]);
    vi.mocked(ProxyRouteService.list).mockResolvedValue([]);
    vi.mocked(NodeService.listNodes).mockResolvedValue([]);

    renderDetail();

    expect(await screen.findByText('Deployment checklist')).toBeTruthy();
    expect(await screen.findByText(/Package #5 imported/)).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Deploy #5' })).toBeTruthy();
    expect(ComputeService.getMetrics).not.toHaveBeenCalled();
  });
});
