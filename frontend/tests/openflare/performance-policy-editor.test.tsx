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
  type PerformancePolicies,
  type PerformancePolicy,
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
});
