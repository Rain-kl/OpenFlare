import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import OpenFlareDashboardPage from '@/app/(main)/page';
import SecuritySettingsPage from '@/app/(main)/security-settings/page';
import {
  isNavGroupActive,
  isOpenFlareConsoleRoute,
  openflareSecurityNavGroup,
  openflareSidebarNav,
  openflareThreatIntelNavGroup,
  visibleGroupItems,
} from '@/lib/navigation/openflare-nav';
import { OptionService, ZoneService } from '@/lib/services/openflare';
import type {
  DashboardOverviewCompact,
  DashboardPressureCompact,
} from '@/lib/services/openflare/types';
import { searchData, searchItems } from '@/lib/utils/search-data';
import zhCN from '@/messages/zh-CN.json';

const { authStateMock } = vi.hoisted(() => ({
  authStateMock: {
    user: {
      id: 1,
      username: 'root',
      is_admin: true,
    } as { id: number; username: string; is_admin: boolean } | null,
    loading: false,
  },
}));

vi.mock('next/navigation', () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  usePathname: () => '/security-settings',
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

vi.mock('next/dynamic', () => ({
  default: () => () => <div data-testid='world-stage-map-stub' />,
}));

vi.mock('echarts-for-react', () => ({
  default: () => <div data-testid='echarts-stub' />,
}));

vi.mock('@/components/providers/auth-provider', () => ({
  useAuth: () => authStateMock,
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/lib/services/openflare')>();
  return {
    ...actual,
    OptionService: {
      list: vi.fn(),
      updateBatch: vi.fn(),
    },
    ZoneService: {
      list: vi.fn(),
      getOverview: vi.fn(),
    },
  };
});

const dashboardFixture: DashboardOverviewCompact = {
  traffic: {
    request_count: 1000,
    error_count: 5,
    status_4xx_count: 4,
    unique_visitors: 120,
    bytes_provided: 1048576,
    bytes_received: 512000,
    estimated_qps: 1.5,
    reported_nodes: 1,
  },
  nodes: [
    [
      1,
      'edge-jp-1',
      'edge-jp-1',
      'Tokyo, Japan',
      35.68,
      139.76,
      'online',
      'healthy',
      'v4.1.1',
      '2026-11-20T03:59:55Z',
      0,
      12,
      34,
      20,
      1000,
      5,
      120,
    ],
  ],
  distributions: {
    source_countries: [['CN', 600]],
    status_codes: [
      ['200', 995],
      ['502', 5],
    ],
    top_domains: [['example.com', 900]],
    top_paths: [['/api/v1/health', 420]],
    top_browsers: [['Chrome', 750]],
    top_operating_systems: [['macOS', 600]],
    top_user_agents: [['Mozilla/5.0 Chrome/120', 750]],
  },
  country_latencies: [['CN', 600, 42.5, 18.2]],
  traffic_24h: [['2026-11-20T03:00:00Z', 1000, 5, 120, 995, 4, 1]],
  capacity_24h: [['2026-11-20T03:00:00Z', 12, 34, 1]],
  network_24h: [['2026-11-20T03:00:00Z', 1024, 4096, 1]],
};

const pressureFixture: DashboardPressureCompact = {
  generated_at: '2026-11-20T04:00:00Z',
  bucket_start: Date.parse('2026-11-20T03:57:00Z') / 1000,
  bucket_seconds: 180,
  buckets: [[360, 18]],
  top_hosts: [['cdn.example.com', 86400]],
  top_ips: [['203.0.113.10', 43200]],
};

class DashboardEventSource extends EventTarget {
  static connections: DashboardEventSource[] = [];

  close = vi.fn();
  onerror?: () => void;

  constructor(
    readonly url: string,
    readonly options: EventSourceInit,
  ) {
    super();
    DashboardEventSource.connections.push(this);
  }

  emit(event: string, data: string) {
    act(() => this.dispatchEvent(new MessageEvent(event, { data })));
  }
}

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

describe('Security menu split, dashboard layout, and global settings', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    authStateMock.user = { id: 1, username: 'root', is_admin: true };
    authStateMock.loading = false;
    vi.mocked(ZoneService.list).mockResolvedValue([]);
    vi.mocked(OptionService.list).mockResolvedValue([
      {
        key: 'edge_default_limit_conn_per_server',
        value: '200',
      },
      {
        key: 'edge_default_limit_conn_per_ip',
        value: '20',
      },
      {
        key: 'edge_default_limit_rate',
        value: '512k',
      },
      {
        key: 'edge_default_limit_req_per_ip',
        value: '10r/s',
      },
    ]);
    vi.mocked(OptionService.updateBatch).mockResolvedValue(undefined);
  });

  afterEach(() => vi.unstubAllGlobals());

  it('replaces /rate-limits with /security-settings in navigation and search metadata', () => {
    expect(openflareSecurityNavGroup.items).toEqual([
      { titleKey: 'waf', url: '/waf' },
      { titleKey: 'attackProtection', url: '/attack-protection' },
      { titleKey: 'securitySettings', url: '/security-settings' },
    ]);
    expect(
      isNavGroupActive('/security-settings', openflareSecurityNavGroup),
    ).toBe(true);
    expect(isOpenFlareConsoleRoute('/security-settings')).toBe(true);
    expect(isOpenFlareConsoleRoute('/rate-limits')).toBe(false);
    expect(searchData.some((item) => item.url === '/rate-limits')).toBe(false);
    expect(
      searchData.some(
        (item) =>
          item.url === '/security-settings' &&
          item.titleKey === 'nav.securitySettings',
      ),
    ).toBe(true);
  });

  it('keeps each investigation URL unique, honors menu visibility and gates new admin entries', () => {
    const routes = [
      '/attack-logs',
      '/access-logs',
      '/ip-profiles',
      '/ip-groups',
      '/intelligence-settings',
    ];
    const nav = openflareSidebarNav.flatMap((entry) =>
      entry.kind === 'group' ? entry.items.map((x) => x.url) : [entry.url],
    );
    expect(nav.filter((path) => routes.includes(path))).toEqual(routes);
    expect(isOpenFlareConsoleRoute('/access-overview')).toBe(false);
    expect(searchData.some((item) => item.url === '/access-overview')).toBe(
      false,
    );
    for (const path of routes) {
      expect(isNavGroupActive(path, openflareThreatIntelNavGroup)).toBe(true);
      expect(isNavGroupActive(path, openflareSecurityNavGroup)).toBe(false);
      expect(isOpenFlareConsoleRoute(path)).toBe(true);
    }
    expect(
      visibleGroupItems(
        openflareThreatIntelNavGroup,
        { '/attack-logs': false },
        true,
      ).map((x) => x.url),
    ).toEqual(routes.filter((url) => url !== '/attack-logs'));
    expect(
      visibleGroupItems(openflareThreatIntelNavGroup, {}, false).map(
        (x) => x.url,
      ),
    ).toEqual(
      routes.filter(
        (x) => !['/ip-profiles', '/intelligence-settings'].includes(x),
      ),
    );
    expect(
      visibleGroupItems(
        openflareThreatIntelNavGroup,
        Object.fromEntries(routes.map((url) => [url, false])),
        true,
      ),
    ).toEqual([]);
    for (const url of [
      '/ip-profiles',
      '/attack-logs',
      '/intelligence-settings',
    ]) {
      expect(searchItems('', false, (k) => k).some((x) => x.url === url)).toBe(
        false,
      );
      expect(
        searchItems('', true, (k) => k).filter((x) => x.url === url),
      ).toHaveLength(1);
    }
  });

  it('places request pressure below 24h request trend and RPS rankings above traffic & capacity trend on dashboard', async () => {
    const user = userEvent.setup();
    DashboardEventSource.connections = [];
    vi.stubGlobal('EventSource', DashboardEventSource);
    const view = renderWithProviders(<OpenFlareDashboardPage />);

    expect(DashboardEventSource.connections).toHaveLength(1);
    const [stream] = DashboardEventSource.connections;
    expect(stream.url).toBe('/api/v1/d/dashboard/overview/events?hours=24');
    expect(stream.options.withCredentials).toBe(true);
    stream.emit('overview', JSON.stringify(dashboardFixture));
    const overviewHeading = await screen.findByRole('heading', {
      name: '总览',
    });
    expect(screen.queryByText('全球延迟视图')).not.toBeInTheDocument();
    expect(screen.getByText('提供的流量')).toBeInTheDocument();
    expect(screen.getByText('1 MB')).toBeInTheDocument();
    expect(screen.getByText('最近 24 小时 · 接收 500 KB')).toBeInTheDocument();
    expect(screen.getByText('最近请求成功率')).toBeInTheDocument();
    expect(screen.getAllByText('99.5%').length).toBeGreaterThan(0);
    expect(screen.getByText('5xx 错误 5 · 占比 0.5%')).toBeInTheDocument();
    expect(screen.queryByText('4xx 请求')).not.toBeInTheDocument();
    expect(screen.queryByText('5xx 请求')).not.toBeInTheDocument();

    const reqTrend = await screen.findByText('24 小时请求趋势');
    const pressure = await screen.findByText('请求压力');
    expect(screen.queryByText('平均 RPS 最高域名')).not.toBeInTheDocument();
    stream.emit('pressure', JSON.stringify(pressureFixture));
    const topHostRps = await screen.findByText('平均 RPS 最高域名');
    const topIpRps = await screen.findByText('平均 RPS 最高 IP');
    const statusDist = await screen.findByText('状态码分布');
    const osDist = await screen.findByText('操作系统分布');
    const topDomain = await screen.findByText('Top Domain');
    const topPaths = await screen.findByText('热门路径');
    const topBrowsers = await screen.findByText('热门浏览器');
    const topUa = await screen.findByText('热门 User-Agent');
    expect(screen.getByText('HTTP 200')).toBeInTheDocument();
    expect(screen.getByText('HTTP 502')).toBeInTheDocument();
    expect(screen.getByText('0.5%')).toBeInTheDocument();
    expect(screen.getByText('macOS')).toBeInTheDocument();
    expect(screen.getByText('100%')).toBeInTheDocument();
    expect(screen.getByText('/api/v1/health')).toBeInTheDocument();
    expect(screen.getByText('Chrome')).toBeInTheDocument();
    expect(screen.getByText('Mozilla/5.0 Chrome/120')).toBeInTheDocument();
    for (const duplicateTitle of [
      '来源分布',
      '设备类型分布',
      '总请求数',
      '总访问量',
      '已传输流量',
      '热门主机',
      '热门 IP',
    ]) {
      expect(screen.queryByText(duplicateTitle)).not.toBeInTheDocument();
    }
    const capacityTrend = await screen.findByText('24 小时业务流量与容量趋势');

    expect(
      overviewHeading.compareDocumentPosition(reqTrend) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      reqTrend.compareDocumentPosition(pressure) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      pressure.compareDocumentPosition(topHostRps) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topHostRps.compareDocumentPosition(topIpRps) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topIpRps.compareDocumentPosition(statusDist) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      statusDist.compareDocumentPosition(osDist) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      osDist.compareDocumentPosition(topDomain) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topDomain.compareDocumentPosition(topPaths) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topPaths.compareDocumentPosition(topBrowsers) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topBrowsers.compareDocumentPosition(topUa) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      topUa.compareDocumentPosition(capacityTrend) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    await user.click(
      screen.getByRole('button', { name: '切换为节点负载排行' }),
    );
    expect(await screen.findByText('节点负载排行')).toBeInTheDocument();
    expect(screen.getAllByText('1,000 次请求').length).toBeGreaterThan(0);
    expect(screen.getByText('CPU 12% · 内存 34%')).toBeInTheDocument();

    const latencyToggle = screen.getByRole('button', {
      name: '切换为全球延迟视图',
    });
    const rangeTrigger = screen.getByRole('button', {
      name: '数据范围：24 小时',
    });
    expect(rangeTrigger).toHaveTextContent('24 小时');
    expect(
      rangeTrigger.compareDocumentPosition(latencyToggle) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      screen.queryByRole('radio', { name: '3 天' }),
    ).not.toBeInTheDocument();

    await user.click(
      screen.getByRole('button', { name: '切换为全球延迟视图' }),
    );
    const latencyHeading = await screen.findByRole('heading', {
      name: '全球延迟视图',
    });
    expect(
      latencyHeading.compareDocumentPosition(reqTrend) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(screen.getAllByText('18.2 ms').length).toBeGreaterThan(0);

    const sortToggle = screen.getByRole('button', {
      name: '请求数从高到低',
    });
    await user.click(sortToggle);
    expect(
      screen.getByRole('button', { name: '请求数从低到高' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '切换为总览视图' }));
    expect(
      await screen.findByRole('heading', { name: '总览' }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '数据范围：24 小时' }));
    await user.click(
      await screen.findByRole('menuitemradio', { name: '7 天' }),
    );
    expect(stream.close).toHaveBeenCalledOnce();
    const filteredStream = DashboardEventSource.connections.at(-1)!;
    expect(filteredStream.url).toBe(
      '/api/v1/d/dashboard/overview/events?hours=168',
    );
    expect(screen.getByRole('heading', { name: '总览' })).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '数据范围：7 天' }),
    ).toHaveTextContent('7 天');
    expect(screen.queryByText('cdn.example.com')).not.toBeInTheDocument();
    filteredStream.emit('section-error', 'pressure');
    expect(screen.getByRole('heading', { name: '总览' })).toBeInTheDocument();
    filteredStream.emit(
      'pressure',
      JSON.stringify({
        ...pressureFixture,
        bucket_seconds: 900,
        top_hosts: [['filtered.example.com', 500]],
      }),
    );
    expect(await screen.findByText('filtered.example.com')).toBeInTheDocument();
    expect(screen.getAllByText('近 7 天平均请求速率')).toHaveLength(2);
    filteredStream.emit(
      'overview',
      JSON.stringify({
        ...dashboardFixture,
        traffic: {
          ...dashboardFixture.traffic,
          request_count: 0,
          error_count: 0,
          bytes_provided: 0,
          bytes_received: 0,
        },
      }),
    );
    expect(await screen.findByText('7天请求')).toBeInTheDocument();
    expect(await screen.findByText('7 天请求趋势')).toBeInTheDocument();
    expect(
      await screen.findByText('7 天业务流量与容量趋势'),
    ).toBeInTheDocument();
    expect(await screen.findByText('最近 7 天暂无请求')).toBeInTheDocument();
    expect(screen.getAllByText('—').length).toBeGreaterThan(0);
    expect(screen.queryByText(/NaN|Infinity/)).not.toBeInTheDocument();

    vi.mocked(ZoneService.list).mockResolvedValue([
      { id: 1, domain: 'example.com' } as never,
    ]);
    vi.mocked(ZoneService.getOverview).mockResolvedValue({
      zone: { id: 1, domain: 'example.com' },
      domains: [{ domain: 'cdn.example.com' }],
    } as never);
    await user.click(screen.getByRole('button', { name: '按域名筛选' }));
    await user.click(
      await screen.findByRole('checkbox', { name: '选择域名 cdn.example.com' }),
    );
    const hostFilteredStream = DashboardEventSource.connections.at(-1)!;
    expect(hostFilteredStream.url).toBe(
      '/api/v1/d/dashboard/overview/events?hours=168&hosts=cdn.example.com',
    );
    view.unmount();
    expect(hostFilteredStream.close).toHaveBeenCalledOnce();
  });

  it('renders and saves global default rate limits in /security-settings with no axe violations', async () => {
    const user = userEvent.setup();
    renderWithProviders(<SecuritySettingsPage />);

    expect(
      await screen.findByRole('heading', { name: '全局设置' }),
    ).toBeInTheDocument();
    const rateInput = await screen.findByLabelText('默认限速');
    expect(rateInput).toHaveValue('512k');

    await user.clear(rateInput);
    await user.type(rateInput, '1M');
    await user.click(screen.getByRole('button', { name: '保存' }));

    await waitFor(() =>
      expect(OptionService.updateBatch).toHaveBeenCalledWith([
        { key: 'edge_default_limit_conn_per_server', value: '200' },
        { key: 'edge_default_limit_conn_per_ip', value: '20' },
        { key: 'edge_default_limit_rate', value: '1m' },
        { key: 'edge_default_limit_req_per_ip', value: '10r/s' },
      ]),
    );

    const results = await axe.run(document.body, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(results.violations).toEqual([]);
  });
});
