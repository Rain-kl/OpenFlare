import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { PolicyEditorPageClient } from '@/app/(main)/performance/editor/page-client';
import PerformancePage from '@/app/(main)/performance/page';
import { PerformanceSection } from '@/app/(main)/proxy-routes/detail/components/performance-section';
import {
  PerformanceService,
  SitePerformanceService,
  type PerformanceParameter,
  type PerformancePolicies,
  type PerformancePolicy,
  type PerformanceRule,
  type SitePerformancePolicies,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

const { pushMock, replaceMock, searchParamsMock } = vi.hoisted(() => ({
  pushMock: vi.fn(),
  replaceMock: vi.fn(),
  searchParamsMock: { current: new URLSearchParams('') },
}));

vi.mock('next/navigation', () => ({
  useRouter: () => ({ push: pushMock, replace: replaceMock }),
  useSearchParams: () => searchParamsMock.current,
}));

vi.mock('next/link', () => ({
  default: ({
    href,
    children,
    ...props
  }: {
    href: string;
    children: ReactNode;
  }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/lib/services/openflare')>();
  return {
    ...actual,
    PerformanceService: {
      list: vi.fn(),
      save: vi.fn(),
      assign: vi.fn(),
      remove: vi.fn(),
    },
    SitePerformanceService: {
      list: vi.fn(),
      save: vi.fn(),
      assign: vi.fn(),
      remove: vi.fn(),
    },
  };
});

const policyFixture: PerformancePolicy = {
  id: 2,
  name: '2C2G',
  is_default: false,
  settings: {
    threads: 2,
    threads_auto: false,
    work_stealing: true,
    upstream_keepalive_pool_size: 128,
    cache_enabled: true,
    cache_distributed_enabled: true,
    ofc_disk_capacity_mib: 500,
  },
};

const listFixture: PerformancePolicies = {
  policies: [policyFixture],
  nodes: [
    { node_id: 'edge-1', name: 'Edge 1', status: 'online', policy_id: 2 },
  ],
  parameters: [
    { key: 'threads', group: 'runtime', default: 1, min: 1, max: 256 },
    { key: 'threads_auto', group: 'runtime', default: false },
    { key: 'work_stealing', group: 'runtime', default: true },
    {
      key: 'upstream_keepalive_pool_size',
      group: 'runtime',
      default: 128,
      min: 1,
      max: 65536,
    },
    { key: 'cache_enabled', group: 'cache', default: true },
    { key: 'cache_distributed_enabled', group: 'cache', default: true },
    {
      key: 'ofc_disk_capacity_mib',
      group: 'cache',
      default: 500,
      min: 0,
      max: 4096,
    },
  ],
};

const sitePolicyFixture: PerformancePolicy = {
  id: 11,
  name: 'Slow Origin',
  is_default: false,
  settings: {
    max_retries: 2,
    read_timeout: 0,
    gzip_enabled: false,
  },
};

const siteListFixture: SitePerformancePolicies = {
  policies: [sitePolicyFixture],
  sites: [
    { id: 101, site_name: 'alpha.example.com', policy_id: 0 },
    { id: 102, site_name: 'beta.example.com', policy_id: 0 },
    { id: 103, site_name: 'gamma.example.com', policy_id: 11 },
  ],
  parameters: [
    { key: 'max_retries', group: 'upstream', default: 3, min: 1, max: 16 },
    { key: 'read_timeout', group: 'upstream', default: 30, min: 0, max: 86400 },
    { key: 'verify_cert', group: 'upstream', default: false },
    {
      key: 'upstream_alpn',
      group: 'upstream',
      default: 'h1',
      choices: ['h1', 'h2h1', 'h2'],
    },
    { key: 'gzip_enabled', group: 'compression', default: true },
  ],
};

const siteV2Parameters: PerformanceParameter[] = [
  ...siteListFixture.parameters,
  { key: 'write_timeout', group: 'upstream', default: 30, min: 0, max: 86400 },
  { key: 'gzip_level', group: 'compression', default: 5, min: 1, max: 9 },
  {
    key: 'gzip_min_length',
    group: 'compression',
    default: 1024,
    min: 0,
    max: 16777216,
  },
];

const responseParameters: PerformanceParameter[] = [
  {
    key: 'response_body_timeout',
    group: 'upstream',
    default: 30,
    min: 0,
    max: 86400,
  },
  {
    key: 'downstream_write_timeout',
    group: 'upstream',
    default: 60,
    min: 0,
    max: 86400,
  },
  { key: 'cache_no_store', group: 'cache', default: false },
  { key: 'flush_immediately', group: 'upstream', default: false },
  { key: 'gzip_enabled', group: 'compression', default: true },
  { key: 'gzip_level', group: 'compression', default: 5, min: 1, max: 9 },
  {
    key: 'gzip_min_length',
    group: 'compression',
    default: 1024,
    min: 0,
    max: 16777216,
  },
];

const ruleParameters: PerformanceParameter[] = [
  {
    key: 'response_header_timeout',
    group: 'upstream',
    default: 30,
    min: 0,
    max: 86400,
  },
  {
    key: 'response_body_timeout',
    group: 'upstream',
    default: 30,
    min: 0,
    max: 86400,
  },
  {
    key: 'downstream_write_timeout',
    group: 'upstream',
    default: 60,
    min: 0,
    max: 86400,
  },
  { key: 'upstream_identity', group: 'upstream', default: false },
  { key: 'cache_bypass', group: 'cache', default: false },
  { key: 'cache_no_store', group: 'cache', default: false },
  { key: 'flush_immediately', group: 'upstream', default: false },
  ...siteV2Parameters,
];

const siteRulePolicyFixture: PerformancePolicy = {
  id: 12,
  name: 'LLM Gateway',
  is_default: false,
  settings: {
    read_timeout: 60,
    rules: [
      {
        phase: 'request',
        match: { method: 'POST', path_prefix: '/v1/' },
        settings: { response_header_timeout: 180, write_timeout: 60 },
      },
      {
        phase: 'response',
        match: { content_type: 'text/event-stream' },
        settings: {
          gzip_enabled: false,
          cache_no_store: true,
          flush_immediately: true,
          response_body_timeout: 90,
        },
      },
    ],
  },
};

const siteListV2Fixture: SitePerformancePolicies = {
  ...siteListFixture,
  policies: [sitePolicyFixture, siteRulePolicyFixture],
  parameters: siteV2Parameters,
  rule_parameters: ruleParameters,
  response_parameters: responseParameters,
};

function renderWithProviders(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <NextIntlClientProvider
      locale='zh-CN'
      messages={zhCN}
      timeZone='Asia/Shanghai'
    >
      <QueryClientProvider client={client}>
        <main>{ui}</main>
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('Performance policy editor secondary page', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    searchParamsMock.current = new URLSearchParams('');
    vi.mocked(PerformanceService.list).mockResolvedValue(listFixture);
    vi.mocked(PerformanceService.save).mockResolvedValue(policyFixture);
  });

  it('links create and edit actions on the list page to /performance/editor', async () => {
    renderWithProviders(<PerformancePage />);

    const createLink = await screen.findByRole('link', { name: '新建策略' });
    expect(createLink).toHaveAttribute('href', '/performance/editor');

    const editLink = await screen.findByRole('link', { name: '编辑策略' });
    expect(editLink).toHaveAttribute('href', '/performance/editor?id=2');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('lists the default first and counts nodes that inherit it', async () => {
    const defaultPolicy: PerformancePolicy = {
      id: 4,
      name: 'Pingora',
      is_default: true,
      settings: { ...policyFixture.settings, threads_auto: true },
    };
    vi.mocked(PerformanceService.list).mockResolvedValue({
      ...listFixture,
      policies: [policyFixture, defaultPolicy],
      nodes: [
        ...listFixture.nodes,
        {
          node_id: 'edge-2',
          name: 'Edge 2',
          status: 'online',
          policy_id: null,
        },
      ],
    });
    renderWithProviders(<PerformancePage />);

    const defaultBadge = await screen.findByText('默认策略');
    const card = defaultBadge.closest<HTMLElement>('[data-slot="card"]');
    expect(card).not.toBeNull();
    if (!card) throw new Error('Default strategy card was not rendered');
    expect(within(card).getByText('1 个节点使用此策略')).toBeInTheDocument();
    expect(
      within(card).getByText('按节点资源自动配置线程与回源连接池'),
    ).toBeInTheDocument();
    expect(
      within(card).queryByRole('button', { name: '分配节点' }),
    ).not.toBeInTheDocument();
    expect(
      within(card).queryByRole('button', { name: '删除策略' }),
    ).not.toBeInTheDocument();
    expect(
      screen.getAllByRole('link', { name: '编辑策略' })[0],
    ).toHaveAttribute('href', '/performance/editor?id=4');
  });

  it('renders switches inside horizontal fields without a dialog or inner scrollbar', async () => {
    const user = userEvent.setup();
    renderWithProviders(<PolicyEditorPageClient />);

    const nameInput = await screen.findByLabelText('策略名称');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: '返回性能策略' })).toHaveAttribute(
      'href',
      '/performance',
    );

    const switches = screen.getAllByRole('switch');
    expect(switches.length).toBe(2);
    for (const sw of switches) {
      const field = sw.closest('[data-slot="field"]');
      expect(field).toHaveAttribute('data-orientation', 'horizontal');
    }

    const panel = screen.getByRole('tabpanel');
    expect(panel).not.toHaveClass('overflow-y-auto');

    const threadsInput = screen.getByLabelText('工作线程数');
    const poolInput = screen.getByLabelText('空闲回源连接池容量');
    expect(threadsInput).not.toBeDisabled();
    expect(poolInput).not.toBeDisabled();
    await user.clear(poolInput);
    await user.type(poolInput, '0');
    await user.click(screen.getByRole('switch', { name: '自动配置' }));
    expect(threadsInput).toBeDisabled();
    expect(poolInput).toBeDisabled();

    await user.type(nameInput, '4C8G');
    await user.click(screen.getByRole('button', { name: '保存策略' }));

    await waitFor(() =>
      expect(PerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: '4C8G',
        settings: {
          threads: 1,
          threads_auto: true,
          work_stealing: true,
          upstream_keepalive_pool_size: 128,
          cache_enabled: true,
          cache_distributed_enabled: true,
          ofc_disk_capacity_mib: 500,
        },
      }),
    );
    expect(pushMock).toHaveBeenCalledWith('/performance');
  });

  it('edits the shared OFC cache capacity and distributed toggle', async () => {
    const user = userEvent.setup();
    searchParamsMock.current = new URLSearchParams('id=2');
    renderWithProviders(<PolicyEditorPageClient />);

    await user.click(await screen.findByRole('tab', { name: '缓存' }));
    await user.click(screen.getByRole('switch', { name: '分布式节点缓存' }));
    const capacity = screen.getByLabelText('OFC 缓存容量');
    expect(capacity).toHaveValue(500);
    await user.clear(capacity);
    await user.type(capacity, '512');
    await user.click(screen.getByRole('button', { name: '保存策略' }));

    await waitFor(() =>
      expect(PerformanceService.save).toHaveBeenCalledWith(
        2,
        expect.objectContaining({
          settings: expect.objectContaining({
            cache_distributed_enabled: false,
            ofc_disk_capacity_mib: 512,
          }),
        }),
      ),
    );
  });

  it('switches to the invalid group tab and focuses invalid fields on submit', async () => {
    const user = userEvent.setup();
    searchParamsMock.current = new URLSearchParams('id=2');
    renderWithProviders(<PolicyEditorPageClient />);

    await screen.findByDisplayValue('2C2G');
    await user.click(screen.getByRole('tab', { name: '缓存' }));
    const capacityInput = screen.getByLabelText('OFC 缓存容量');
    await user.clear(capacityInput);
    await user.type(capacityInput, '4097');

    await user.click(screen.getByRole('tab', { name: '运行时' }));
    await user.click(screen.getByRole('button', { name: '保存策略' }));

    expect(PerformanceService.save).not.toHaveBeenCalled();
    const invalidCapacity = await screen.findByLabelText('OFC 缓存容量');
    expect(invalidCapacity).toHaveAttribute('aria-invalid', 'true');
    expect(screen.getByText('允许范围为 0 至 4096。')).toBeInTheDocument();
  });

  it('updates an existing policy when id query parameter is provided', async () => {
    const user = userEvent.setup();
    searchParamsMock.current = new URLSearchParams('id=2');
    renderWithProviders(<PolicyEditorPageClient />);

    const nameInput = await screen.findByDisplayValue('2C2G');
    await user.clear(nameInput);
    await user.type(nameInput, '2C4G');
    await user.click(screen.getByRole('button', { name: '保存策略' }));

    await waitFor(() =>
      expect(PerformanceService.save).toHaveBeenCalledWith(
        2,
        expect.objectContaining({ name: '2C4G' }),
      ),
    );
    expect(pushMock).toHaveBeenCalledWith('/performance');
  });

  it('handles invalid and missing policy ids gracefully', async () => {
    searchParamsMock.current = new URLSearchParams('id=invalid');
    const { unmount } = renderWithProviders(<PolicyEditorPageClient />);
    expect(await screen.findByText('无效的性能策略 ID。')).toBeInTheDocument();
    expect(PerformanceService.list).not.toHaveBeenCalled();
    unmount();

    searchParamsMock.current = new URLSearchParams('id=999');
    renderWithProviders(<PolicyEditorPageClient />);
    expect(await screen.findByText('未找到该性能策略。')).toBeInTheDocument();
  });

  it('has no axe-core accessibility violations', async () => {
    renderWithProviders(<PolicyEditorPageClient />);
    await screen.findByLabelText('策略名称');
    const results = await axe.run(document.body, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(results.violations).toEqual([]);
  });
});

describe('Site performance policies and route assignment', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    searchParamsMock.current = new URLSearchParams('');
    vi.mocked(PerformanceService.list).mockResolvedValue(listFixture);
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListFixture);
    vi.mocked(SitePerformanceService.save).mockResolvedValue(sitePolicyFixture);
    vi.mocked(SitePerformanceService.assign).mockResolvedValue(undefined);
    vi.mocked(SitePerformanceService.remove).mockResolvedValue(undefined);
  });

  it('switches to site tab, batch-assigns selected sites, and batch-clears assigned sites', async () => {
    const user = userEvent.setup();
    const { rerender } = renderWithProviders(<PerformancePage />);

    await user.click(await screen.findByTestId('performance-site-tab'));
    expect(replaceMock).toHaveBeenCalledWith('/performance?scope=site');

    searchParamsMock.current = new URLSearchParams('scope=site');
    rerender(
      <NextIntlClientProvider
        locale='zh-CN'
        messages={zhCN}
        timeZone='Asia/Shanghai'
      >
        <QueryClientProvider
          client={
            new QueryClient({
              defaultOptions: {
                queries: { retry: false },
                mutations: { retry: false },
              },
            })
          }
        >
          <main>
            <PerformancePage />
          </main>
        </QueryClientProvider>
      </NextIntlClientProvider>,
    );

    await user.click(await screen.findByTestId('assign-sites-11'));
    await user.click(screen.getByTestId('select-sites'));
    await user.click(screen.getByTestId('save-sites'));
    await waitFor(() =>
      expect(SitePerformanceService.assign).toHaveBeenCalledWith(
        11,
        [101, 102],
      ),
    );

    await user.click(await screen.findByTestId('assign-sites-11'));
    await user.click(screen.getByTestId('clear-sites'));
    await user.click(screen.getByTestId('site-103'));
    await user.click(screen.getByTestId('save-sites'));
    await waitFor(() =>
      expect(SitePerformanceService.assign).toHaveBeenCalledWith(0, [103]),
    );
  });

  it('saves sparse overrides with false/0, resets fields to inherit, and supports copy mode', async () => {
    const user = userEvent.setup();
    searchParamsMock.current = new URLSearchParams('scope=site');
    const { unmount } = renderWithProviders(<PolicyEditorPageClient />);

    await user.type(
      await screen.findByTestId('performance-name'),
      'Site Custom',
    );
    await user.type(screen.getByTestId('performance-max_retries'), '4');
    await user.click(screen.getByTestId('inherit-max_retries'));
    await user.type(screen.getByTestId('performance-read_timeout'), '0');

    await user.click(screen.getByTestId('performance-group-compression'));
    await user.click(screen.getByTestId('performance-gzip_enabled'));
    await user.click(
      await screen.findByTestId('performance-gzip_enabled-false'),
    );

    await user.click(screen.getByTestId('performance-save'));
    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'Site Custom',
        settings: {
          read_timeout: 0,
          gzip_enabled: false,
        },
      }),
    );
    expect(pushMock).toHaveBeenCalledWith('/performance?scope=site');
    unmount();

    searchParamsMock.current = new URLSearchParams('scope=site&id=11&copy=1');
    renderWithProviders(<PolicyEditorPageClient />);
    const copyName = await screen.findByTestId('performance-name');
    expect(copyName).toHaveValue('');
    await user.type(copyName, 'Slow Origin Copy');
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'Slow Origin Copy',
        settings: sitePolicyFixture.settings,
      }),
    );
  });

  it('assigns or clears a site policy in proxy route details', async () => {
    const user = userEvent.setup();
    const { unmount } = renderWithProviders(
      <PerformanceSection siteId={101} />,
    );

    await user.click(await screen.findByTestId('site-policy'));
    await user.click(await screen.findByTestId('site-policy-11'));
    await user.click(screen.getByTestId('site-policy-save'));

    await waitFor(() =>
      expect(SitePerformanceService.assign).toHaveBeenCalledWith(11, [101]),
    );
    unmount();

    renderWithProviders(<PerformanceSection siteId={103} />);
    await user.click(await screen.findByTestId('site-policy'));
    await user.click(await screen.findByTestId('site-policy-0'));
    await user.click(screen.getByTestId('site-policy-save'));

    await waitFor(() =>
      expect(SitePerformanceService.assign).toHaveBeenCalledWith(0, [103]),
    );
  });

  it('applies streaming and LLM presets and saves sparse conditional rules', async () => {
    const user = userEvent.setup();
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListV2Fixture);
    searchParamsMock.current = new URLSearchParams('scope=site');
    renderWithProviders(<PolicyEditorPageClient />);

    const streamPreset = await screen.findByTestId('preset-stream');
    expect(screen.getByTestId('preset-llm')).toBeInTheDocument();
    await user.click(streamPreset);

    expect(screen.queryByTestId('preset-stream')).not.toBeInTheDocument();
    expect(screen.queryByTestId('preset-llm')).not.toBeInTheDocument();
    expect(screen.getByTestId('rule-0-content_type')).toHaveValue(
      'text/event-stream',
    );
    expect(screen.getByTestId('rule-0-response_body_timeout')).toHaveValue(90);
    expect(screen.queryByTestId('rule-1')).not.toBeInTheDocument();

    await user.click(screen.getByTestId('rule-0-delete'));
    expect(screen.getByTestId('preset-stream')).toBeInTheDocument();
    await user.click(screen.getByTestId('preset-llm'));

    expect(screen.getByTestId('rule-0-path_prefix')).toHaveValue('/v1/');
    expect(screen.queryByTestId('rule-0-path')).not.toBeInTheDocument();
    expect(screen.getByTestId('rule-0-response_header_timeout')).toHaveValue(
      180,
    );
    expect(screen.getByTestId('rule-0-write_timeout')).toHaveValue(60);

    expect(screen.queryByTestId('rule-1-content_type')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('rule-1-toggle'));
    expect(screen.getByTestId('rule-1-content_type')).toHaveValue(
      'text/event-stream',
    );
    expect(screen.getByTestId('rule-1-response_body_timeout')).toHaveValue(90);

    await user.type(screen.getByTestId('performance-name'), 'LLM Stream');
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'LLM Stream',
        settings: {
          rules: [
            {
              phase: 'request',
              match: { method: 'POST', path_prefix: '/v1/' },
              settings: { response_header_timeout: 180, write_timeout: 60 },
            },
            {
              phase: 'response',
              match: { content_type: 'text/event-stream' },
              settings: {
                gzip_enabled: false,
                cache_no_store: true,
                flush_immediately: true,
                response_body_timeout: 90,
              },
            },
          ],
        },
      }),
    );
  });

  it('edits, filters phase parameters, reorders within phase only, and removes rules sparsely', async () => {
    const user = userEvent.setup();
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListV2Fixture);
    searchParamsMock.current = new URLSearchParams('scope=site');
    renderWithProviders(<PolicyEditorPageClient />);

    await user.click(await screen.findByTestId('add-request'));
    expect(screen.queryByTestId('rule-0-content_type')).not.toBeInTheDocument();
    expect(screen.queryByTestId('rule-0-status')).not.toBeInTheDocument();

    await user.click(screen.getByTestId('rule-0-method'));
    await user.click(await screen.findByTestId('rule-0-method-GET'));

    await user.click(screen.getByTestId('rule-0-path-mode-path'));
    await user.type(screen.getByTestId('rule-0-path'), '/api/chat');
    expect(screen.queryByTestId('rule-0-path_prefix')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('rule-0-path-mode-path_prefix'));
    expect(screen.getByTestId('rule-0-path_prefix')).toHaveValue('/api/chat');
    await user.clear(screen.getByTestId('rule-0-path_prefix'));
    await user.type(screen.getByTestId('rule-0-path_prefix'), '/api/');
    expect(screen.queryByTestId('rule-0-path')).not.toBeInTheDocument();

    await user.type(screen.getByTestId('rule-0-header_name'), 'X-Stream');
    await user.type(screen.getByTestId('rule-0-header_value'), '1');

    await user.click(screen.getByTestId('rule-0-add-field'));
    expect(
      await screen.findByTestId('rule-0-add-upstream_identity'),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId('rule-0-add-cache_bypass'));
    await user.click(screen.getByTestId('rule-0-cache_bypass-true'));

    await user.click(screen.getByTestId('rule-0-add-field'));
    await user.click(
      await screen.findByTestId('rule-0-add-response_header_timeout'),
    );
    expect(
      screen.getByTestId('rule-0-response_header_timeout'),
    ).toBeInTheDocument();
    await user.click(
      screen.getByTestId('rule-0-remove-response_header_timeout'),
    );
    expect(
      screen.queryByTestId('rule-0-response_header_timeout'),
    ).not.toBeInTheDocument();

    await user.click(screen.getByTestId('add-response'));
    expect(screen.getByTestId('rule-1-content_type')).toBeInTheDocument();
    expect(screen.getByTestId('rule-1-status')).toBeInTheDocument();

    await user.click(screen.getByTestId('rule-1-add-field'));
    const addFlush = await screen.findByTestId('rule-1-add-flush_immediately');
    expect(
      screen.queryByTestId('rule-1-add-cache_bypass'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('rule-1-add-upstream_identity'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('rule-1-add-response_header_timeout'),
    ).not.toBeInTheDocument();
    await user.click(addFlush);
    await user.click(screen.getByTestId('rule-1-flush_immediately-true'));

    await user.type(screen.getByTestId('rule-1-content_type'), 'text/*');
    await user.type(screen.getByTestId('rule-1-status'), '200');

    // Single rule in each phase cannot reorder across phases.
    expect(screen.getByTestId('rule-0-up')).toBeDisabled();
    expect(screen.getByTestId('rule-0-down')).toBeDisabled();
    expect(screen.getByTestId('rule-1-up')).toBeDisabled();
    expect(screen.getByTestId('rule-1-down')).toBeDisabled();

    // Collapsed request summary retains header_value.
    await user.click(screen.getByTestId('rule-0-toggle'));
    expect(screen.getByTestId('rule-0')).toHaveTextContent('X-Stream = 1');

    // Adding a second request rule enables phase-local sorting only.
    await user.click(screen.getByTestId('add-request'));
    await user.click(screen.getByTestId('rule-2-path-mode-path_prefix'));
    await user.type(screen.getByTestId('rule-2-path_prefix'), '/priority/');
    await user.click(screen.getByTestId('rule-2-add-field'));
    await user.click(await screen.findByTestId('rule-2-add-cache_no_store'));
    await user.click(screen.getByTestId('rule-2-cache_no_store-true'));

    expect(screen.getByTestId('rule-0-down')).toBeEnabled();
    expect(screen.getByTestId('rule-2-up')).toBeEnabled();
    await user.click(screen.getByTestId('rule-2-up'));

    expect(screen.getByTestId('rule-0-path_prefix')).toHaveValue('/priority/');
    expect(screen.getByTestId('rule-1-toggle')).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    await user.click(screen.getByTestId('rule-1-toggle'));
    expect(screen.getByTestId('rule-1-content_type')).toHaveValue('text/*');

    await user.type(screen.getByTestId('performance-name'), 'Ordered Rules');
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'Ordered Rules',
        settings: {
          rules: [
            {
              phase: 'request',
              match: { path_prefix: '/priority/' },
              settings: { cache_no_store: true },
            },
            {
              phase: 'response',
              match: { content_type: 'text/*', status: 200 },
              settings: { flush_immediately: true },
            },
            {
              phase: 'request',
              match: {
                method: 'GET',
                path_prefix: '/api/',
                header_name: 'X-Stream',
                header_value: '1',
              },
              settings: { cache_bypass: true },
            },
          ],
        },
      }),
    );
  });

  it('opens the simulator popup, preserves input, and computes source precedence', async () => {
    const user = userEvent.setup();
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListV2Fixture);
    searchParamsMock.current = new URLSearchParams('scope=site&id=12');
    renderWithProviders(<PolicyEditorPageClient />);

    await user.click(await screen.findByTestId('open-simulator'));
    const dialog = await screen.findByTestId('simulator-dialog');
    expect(dialog).toBeInTheDocument();
    expect(
      within(dialog).getByText('response_header_timeout'),
    ).toBeInTheDocument();
    expect(within(dialog).getAllByText('请求 #1').length).toBeGreaterThan(0);
    expect(within(dialog).getAllByText('响应 #1').length).toBeGreaterThan(0);
    expect(within(dialog).getByText('站点基础')).toBeInTheDocument();

    const pathInput = screen.getByTestId('sim-path');
    await user.clear(pathInput);
    await user.type(pathInput, '/health');
    await user.click(screen.getByTestId('sim-close'));
    expect(screen.queryByTestId('simulator-dialog')).not.toBeInTheDocument();

    // Reopening preserves entered path.
    await user.click(screen.getByTestId('open-simulator'));
    expect(screen.getByTestId('sim-path')).toHaveValue('/health');
  });

  it('preserves rules when copying, omits empty rules on save, and shows rule count on site list', async () => {
    const user = userEvent.setup();
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListV2Fixture);
    searchParamsMock.current = new URLSearchParams('scope=site');
    const { unmount: unmountList } = renderWithProviders(<PerformancePage />);

    expect(
      await screen.findByText('回源读取超时 · 2 条条件规则'),
    ).toBeInTheDocument();
    unmountList();

    searchParamsMock.current = new URLSearchParams('scope=site&id=12&copy=1');
    const { unmount: unmountCopy } = renderWithProviders(
      <PolicyEditorPageClient />,
    );

    const copyName = await screen.findByTestId('performance-name');
    expect(copyName).toHaveValue('');
    expect(screen.getByTestId('performance-read_timeout')).toHaveValue(60);
    expect(screen.getByTestId('rule-0')).toBeInTheDocument();
    expect(screen.getByTestId('rule-1')).toBeInTheDocument();

    await user.type(copyName, 'Copied LLM');
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'Copied LLM',
        settings: siteRulePolicyFixture.settings,
      }),
    );
    unmountCopy();

    searchParamsMock.current = new URLSearchParams('scope=site&id=12');
    renderWithProviders(<PolicyEditorPageClient />);
    await screen.findByTestId('rule-0');
    await user.click(screen.getByTestId('rule-0-delete'));
    await user.click(screen.getByTestId('rule-0-delete'));
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(12, {
        name: 'LLM Gateway',
        settings: { read_timeout: 60 },
      }),
    );
    const savedCall = vi.mocked(SitePerformanceService.save).mock.calls[1]?.[1];
    expect(savedCall?.settings).not.toHaveProperty('rules');
  });

  it('keeps node editor and v1 site schema compatible and enforces the 32-rule limit', async () => {
    const { unmount: unmountNode } = renderWithProviders(
      <PolicyEditorPageClient />,
    );
    await screen.findByTestId('performance-name');
    expect(screen.queryByTestId('add-request')).not.toBeInTheDocument();
    expect(screen.queryByTestId('add-response')).not.toBeInTheDocument();
    expect(screen.queryByTestId('preset-stream')).not.toBeInTheDocument();
    expect(screen.queryByTestId('preset-llm')).not.toBeInTheDocument();
    unmountNode();

    searchParamsMock.current = new URLSearchParams('scope=site');
    const { unmount: unmountV1 } = renderWithProviders(
      <PolicyEditorPageClient />,
    );
    await screen.findByTestId('performance-name');
    expect(screen.queryByTestId('add-request')).not.toBeInTheDocument();
    expect(screen.queryByTestId('preset-stream')).not.toBeInTheDocument();
    unmountV1();

    const maxRules: PerformanceRule[] = Array.from({ length: 32 }, (_, i) => ({
      phase: 'request',
      match: { path: `/p/${i}` },
      settings: { cache_bypass: true },
    }));
    vi.mocked(SitePerformanceService.list).mockResolvedValue({
      ...siteListV2Fixture,
      policies: [
        {
          id: 13,
          name: 'Max Rules',
          is_default: false,
          settings: { rules: maxRules },
        },
      ],
    });
    searchParamsMock.current = new URLSearchParams('scope=site&id=13');
    renderWithProviders(<PolicyEditorPageClient />);

    expect(await screen.findByTestId('add-request')).toBeDisabled();
    expect(screen.getByTestId('add-response')).toBeDisabled();
    expect(screen.getByTestId('preset-menu')).toBeDisabled();
  });

  it('blocks invalid rules on submit and clears errors once fixed', async () => {
    const user = userEvent.setup();
    vi.mocked(SitePerformanceService.list).mockResolvedValue(siteListV2Fixture);
    searchParamsMock.current = new URLSearchParams('scope=site');
    renderWithProviders(<PolicyEditorPageClient />);

    await user.type(
      await screen.findByTestId('performance-name'),
      'Validation Test',
    );
    await user.click(screen.getByTestId('add-request'));
    await user.click(screen.getByTestId('performance-save'));

    expect(SitePerformanceService.save).not.toHaveBeenCalled();
    expect(
      screen.getByText('请至少设置一个匹配条件。 请至少添加一个覆盖参数。'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('rule-0-path-mode-path'));
    await user.type(screen.getByTestId('rule-0-path'), 'api/v1?x=1');
    await user.type(screen.getByTestId('rule-0-header_name'), 'X-Api');
    await user.click(screen.getByTestId('rule-0-add-field'));
    await user.click(await screen.findByTestId('rule-0-add-cache_bypass'));
    await user.click(screen.getByTestId('performance-save'));

    expect(SitePerformanceService.save).not.toHaveBeenCalled();
    expect(
      screen.getByText('路径须以 / 开头，且不含 ?、# 或空格。'),
    ).toBeInTheDocument();
    expect(
      screen.getByText('请求头名称与值必须成对填写。'),
    ).toBeInTheDocument();

    await user.clear(screen.getByTestId('rule-0-path'));
    await user.type(screen.getByTestId('rule-0-path'), '/api/v1');
    await user.type(screen.getByTestId('rule-0-header_value'), 'secret');

    await user.click(screen.getByTestId('add-response'));
    await user.type(screen.getByTestId('rule-1-content_type'), '*/*');
    expect(
      screen.getByText('须为 type/subtype 或 type/*，禁止 */* 或局部通配。'),
    ).toBeInTheDocument();
    await user.clear(screen.getByTestId('rule-1-content_type'));
    await user.type(
      screen.getByTestId('rule-1-content_type'),
      'text/event-stream',
    );
    await user.type(screen.getByTestId('rule-1-status'), '600');
    await user.click(screen.getByTestId('rule-1-add-field'));
    await user.click(
      await screen.findByTestId('rule-1-add-response_body_timeout'),
    );
    const timeoutInput = screen.getByTestId('rule-1-response_body_timeout');
    await user.clear(timeoutInput);
    await user.type(timeoutInput, '86401');

    await user.click(screen.getByTestId('rule-1-toggle'));
    expect(screen.queryByTestId('rule-1-status')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('performance-save'));

    expect(SitePerformanceService.save).not.toHaveBeenCalled();
    expect(screen.getByTestId('rule-1-status')).toBeInTheDocument();
    expect(
      screen.getByText('响应状态码须为 200 至 599 的整数。'),
    ).toBeInTheDocument();

    await user.clear(screen.getByTestId('rule-1-status'));
    await user.type(screen.getByTestId('rule-1-status'), '200');
    await user.clear(screen.getByTestId('rule-1-response_body_timeout'));
    await user.type(screen.getByTestId('rule-1-response_body_timeout'), '90');
    await user.click(screen.getByTestId('performance-save'));

    await waitFor(() =>
      expect(SitePerformanceService.save).toHaveBeenCalledWith(undefined, {
        name: 'Validation Test',
        settings: {
          rules: [
            {
              phase: 'request',
              match: {
                path: '/api/v1',
                header_name: 'X-Api',
                header_value: 'secret',
              },
              settings: { cache_bypass: false },
            },
            {
              phase: 'response',
              match: { content_type: 'text/event-stream', status: 200 },
              settings: { response_body_timeout: 90 },
            },
          ],
        },
      }),
    );
  });
});
