import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { SmartDNSInstancesTab } from '@/app/(main)/dns/smartdns/instances-tab';
import { SmartDNSOverviewTab } from '@/app/(main)/dns/smartdns/overview-tab';
import { SmartDNSSettingsTab } from '@/app/(main)/dns/smartdns/settings-tab';
import {
  SmartDNSService,
  type SmartDNSInstance,
  type SmartDNSOverview,
} from '@/lib/services/openflare';
import en from '@/messages/en.json';
import ru from '@/messages/ru.json';
import zhCN from '@/messages/zh-CN.json';

vi.mock('@/lib/services/openflare', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/lib/services/openflare')>();
  return {
    ...actual,
    SmartDNSService: {
      ...actual.SmartDNSService,
      getOverview: vi.fn(),
      getSettings: vi.fn(),
      listInstances: vi.fn(),
    },
  };
});

const baseOverview: SmartDNSOverview = {
  enabled: true,
  delegation_domain: 'sdns.example.com',
  total_instances: 1,
  online_instances: 0,
  total_qps: 0,
  avg_p50_ms: 0,
  avg_p95_ms: 0,
  avg_p99_ms: 0,
  avg_cache_hit_ratio: 0,
  active_policies: 1,
  managed_domains: 1,
  snapshot_version: 2,
  snapshot_etag: 'v2',
  window: '24h',
  series: [],
};

const legacyEmbeddedInstance: SmartDNSInstance = {
  id: 1,
  instance_id: 'dns-embedded',
  name: 'Embedded SmartDNS',
  mode: 'embedded',
  public_addr: '',
  listen_addr: ':53',
  geo_name: '',
  version: 'embedded-go',
  status: 'offline',
  connected: false,
  snapshot_version: 1,
  snapshot_etag: 'v1',
  qps: 0,
  p50_ms: 0,
  p95_ms: 0,
  p99_ms: 0,
  success_total: 0,
  error_total: 0,
  cache_hit_ratio: 0,
  cpu_usage_percent: 0,
  memory_usage_percent: 0,
  last_seen_at: '2026-12-27T00:00:00Z',
  last_error: '',
  quarantined_at: null,
  quarantine_reason: '',
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-12-27T00:00:00Z',
};

function renderWithProviders(
  ui: React.ReactElement,
  locale: 'zh-CN' | 'en' | 'ru' = 'zh-CN',
  messages: typeof zhCN | typeof en | typeof ru = zhCN,
  onError?: (error: Error) => void,
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return render(
    <NextIntlClientProvider
      locale={locale}
      messages={messages}
      timeZone='Asia/Shanghai'
      onError={onError}
    >
      <QueryClientProvider client={client}>{ui}</QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('SmartDNS embedded retirement warnings', () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it.each([
    { locale: 'zh-CN' as const, messages: zhCN },
    { locale: 'en' as const, messages: en },
    { locale: 'ru' as const, messages: ru },
  ])(
    'shows overview warnings and navigates to instances in $locale',
    async ({ locale, messages }) => {
      const i18nErrors: Error[] = [];
      const onOpenInstances = vi.fn();
      vi.mocked(SmartDNSService.getOverview).mockResolvedValue(baseOverview);
      vi.mocked(SmartDNSService.listInstances).mockResolvedValue([
        legacyEmbeddedInstance,
      ]);

      renderWithProviders(
        <SmartDNSOverviewTab onOpenInstances={onOpenInstances} />,
        locale,
        messages,
        (err) => i18nErrors.push(err),
      );

      expect(
        await screen.findByTestId('smartdns-legacy-embedded-alert'),
      ).toBeVisible();
      expect(
        await screen.findByTestId('smartdns-no-online-alert'),
      ).toBeVisible();
      expect(
        screen.queryByTestId('smartdns-legacy-open-instances'),
      ).not.toBeInTheDocument();

      const user = userEvent.setup();
      await user.click(screen.getByTestId('smartdns-no-online-open-instances'));
      expect(onOpenInstances).toHaveBeenCalledTimes(1);
      expect(i18nErrors).toEqual([]);
    },
  );

  it('hides overview warnings when standalone instance is online without legacy rows', async () => {
    vi.mocked(SmartDNSService.getOverview).mockResolvedValue({
      ...baseOverview,
      online_instances: 1,
    });
    vi.mocked(SmartDNSService.listInstances).mockResolvedValue([]);

    renderWithProviders(<SmartDNSOverviewTab onOpenInstances={vi.fn()} />);
    await screen.findByText('1 / 1');
    expect(
      screen.queryByTestId('smartdns-legacy-embedded-alert'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('smartdns-no-online-alert'),
    ).not.toBeInTheDocument();
  });

  it('shows no-online warning in delegation settings when enabled with delegation domain', async () => {
    const onOpenInstances = vi.fn();
    vi.mocked(SmartDNSService.getSettings).mockResolvedValue({
      enabled: true,
      delegation_domain: 'sdns.example.com',
      ns_hosts: ['ns1.example.com'],
      default_ttl: 60,
      snapshot_interval_seconds: 10,
      update_repo: 'Rain-kl/OpenFlare',
      discovery_token: 'test-token',
    });
    vi.mocked(SmartDNSService.getOverview).mockResolvedValue(baseOverview);

    renderWithProviders(
      <SmartDNSSettingsTab onOpenInstances={onOpenInstances} />,
    );

    expect(
      await screen.findByTestId('smartdns-settings-no-online-alert'),
    ).toBeVisible();
    const user = userEvent.setup();
    await user.click(screen.getByTestId('smartdns-settings-open-instances'));
    expect(onOpenInstances).toHaveBeenCalledTimes(1);
  });

  it('flags legacy embedded rows as retired and omits token rotation in instances tab', async () => {
    vi.mocked(SmartDNSService.listInstances).mockResolvedValue([
      legacyEmbeddedInstance,
    ]);

    renderWithProviders(<SmartDNSInstancesTab />);

    expect(
      await screen.findByTestId('smartdns-instances-legacy-alert'),
    ).toBeVisible();
    expect(screen.getByTestId('smartdns-instance-retired-badge')).toBeVisible();
    // Actions for legacy embedded rows: Edit, Quarantine, Delete (no Remote Update, no Rotate Token).
    const row = screen
      .getByTestId('smartdns-instance-retired-badge')
      .closest('tr');
    expect(row).not.toBeNull();
    const actionButtons = within(row as HTMLElement).getAllByRole('button');
    expect(actionButtons).toHaveLength(3);
    expect(
      actionButtons.map((button) => button.getAttribute('aria-label')),
    ).not.toContain(zhCN.smartdns.instances.rotateToken);
  });
});
