import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { VersionHistoryCard } from '@/app/(main)/admin/settings/components/version-history-card';
import { VersionNoticeModal } from '@/components/layout/version-notice-modal';
import zhCN from '@/messages/zh-CN.json';

const {
  useUserMock,
  usePublicConfigMock,
  getPendingVersionNoticesMock,
  confirmVersionNoticesMock,
  getVersionUpgradesMock,
} = vi.hoisted(() => ({
  useUserMock: vi.fn(),
  usePublicConfigMock: vi.fn(),
  getPendingVersionNoticesMock: vi.fn(),
  confirmVersionNoticesMock: vi.fn(),
  getVersionUpgradesMock: vi.fn(),
}));

vi.mock('@/contexts/user-context', () => ({
  useUser: () => useUserMock(),
}));

vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => usePublicConfigMock(),
}));

vi.mock('@/lib/services', () => ({
  default: {
    user: {
      getPendingVersionNotices: (...args: unknown[]) =>
        getPendingVersionNoticesMock(...args),
      confirmVersionNotices: (...args: unknown[]) =>
        confirmVersionNoticesMock(...args),
    },
    adminStatus: {
      getVersionUpgrades: (...args: unknown[]) =>
        getVersionUpgradesMock(...args),
    },
  },
}));

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

function renderWithProviders(ui: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(
    <NextIntlClientProvider
      locale='zh-CN'
      messages={zhCN}
      timeZone='Asia/Shanghai'
    >
      <QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('Platform version upgrade modal and history', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useUserMock.mockReturnValue({
      user: { id: '1', username: 'admin', is_admin: true },
      loading: false,
    });
    usePublicConfigMock.mockReturnValue({
      config: { demo_mode: 'false' },
      loading: false,
    });
  });

  it('displays consolidated 4.1 -> 4.3 upgrade modal and acknowledges all applied versions', async () => {
    const user = userEvent.setup();
    getPendingVersionNoticesMock.mockResolvedValue({
      current_version: '4.3.0',
      from_version: '4.1.0',
      notices: [
        {
          version: '4.2.0',
          title: 'OpenFlare 4.2.0',
          summary: 'SmartDNS release',
          notice_kind: 'upgrade',
          notice_scope: 'admin',
          require_consent: false,
          applied_at: '2026-12-10T01:00:00Z',
        },
        {
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Edge compute and mesh release',
          notice_kind: 'upgrade',
          notice_scope: 'admin',
          require_consent: false,
          applied_at: '2026-12-10T01:00:05Z',
        },
      ],
    });
    confirmVersionNoticesMock.mockResolvedValue(undefined);

    const { container } = renderWithProviders(<VersionNoticeModal />);

    expect(await screen.findByText('平台已升级至 v4.3.0')).toBeInTheDocument();
    expect(screen.getByText('SmartDNS release')).toBeInTheDocument();
    expect(
      screen.getByText('Edge compute and mesh release'),
    ).toBeInTheDocument();

    const a11yResults = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11yResults.violations).toEqual([]);

    await user.click(screen.getByRole('button', { name: '确认升级结果' }));

    await waitFor(() => {
      expect(confirmVersionNoticesMock).toHaveBeenCalledWith({
        versions: ['4.2.0', '4.3.0'],
        accepted: true,
      });
    });
  });

  it('supports remind-later dismissal for informational upgrade notices without confirming in DB', async () => {
    const user = userEvent.setup();
    getPendingVersionNoticesMock.mockResolvedValue({
      current_version: '4.3.0',
      from_version: '4.2.0',
      notices: [
        {
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Release notes',
          notice_kind: 'upgrade',
          notice_scope: 'admin',
          require_consent: false,
        },
      ],
    });

    renderWithProviders(<VersionNoticeModal />);
    expect(await screen.findByText('平台已升级至 v4.3.0')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '稍后提醒' }));
    await waitFor(() => {
      expect(screen.queryByText('平台已升级至 v4.3.0')).not.toBeInTheDocument();
    });
    expect(confirmVersionNoticesMock).not.toHaveBeenCalled();
  });

  it('blocks consent modal confirmation until checkbox is checked and recovers on API failure', async () => {
    const user = userEvent.setup();
    useUserMock.mockReturnValue({
      user: { id: '9', username: 'member', is_admin: false },
      loading: false,
    });
    getPendingVersionNoticesMock.mockResolvedValue({
      current_version: '4.4.0',
      from_version: '',
      notices: [
        {
          version: '4.4.0',
          title: '隐私许可与使用说明',
          summary: '请仔细阅读并确认隐私条款。',
          notice_kind: 'consent',
          notice_scope: 'all_users',
          require_consent: true,
        },
      ],
    });
    confirmVersionNoticesMock.mockRejectedValueOnce(
      new Error('network timeout'),
    );
    confirmVersionNoticesMock.mockResolvedValueOnce(undefined);

    renderWithProviders(<VersionNoticeModal />);

    expect(
      await screen.findByText('平台许可与使用说明确认'),
    ).toBeInTheDocument();
    const confirmButton = screen.getByRole('button', { name: '同意并继续' });
    expect(confirmButton).toBeDisabled();

    await user.keyboard('{Escape}');
    expect(screen.getByText('平台许可与使用说明确认')).toBeInTheDocument();

    await user.click(
      screen.getByRole('checkbox', {
        name: '我已完整阅读并同意上述条款与使用说明。',
      }),
    );
    expect(confirmButton).toBeEnabled();

    await user.click(confirmButton);
    expect(await screen.findByText(/network timeout/)).toBeInTheDocument();
    expect(screen.getByText('平台许可与使用说明确认')).toBeInTheDocument();

    await user.click(confirmButton);
    await waitFor(() => {
      expect(confirmVersionNoticesMock).toHaveBeenCalledTimes(2);
    });
  });

  it('skips querying version notices when demo mode is active', () => {
    usePublicConfigMock.mockReturnValue({
      config: { demo_mode: 'true' },
      loading: false,
    });

    renderWithProviders(<VersionNoticeModal />);
    expect(getPendingVersionNoticesMock).not.toHaveBeenCalled();
  });

  it('renders admin version upgrade history table with apply, failure, and ack states', async () => {
    getVersionUpgradesMock.mockResolvedValue({
      current_version: '4.4.0',
      build_version: 'v4.4.0',
      build_time: '2026-12-10T01:00:00Z',
      items: [
        {
          id: 3,
          version: '4.4.0',
          title: 'Privacy License',
          summary: 'Accept terms.',
          notice_kind: 'consent',
          notice_scope: 'all_users',
          require_consent: true,
          is_applied: true,
          applied_at: '2026-12-10T01:05:00Z',
          apply_error: '',
          is_confirmed: false,
          confirmed_by: 0,
          ack_count: 3,
          created_at: '2026-12-10T01:05:00Z',
        },
        {
          id: 2,
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Compute release',
          notice_kind: 'upgrade',
          notice_scope: 'admin',
          require_consent: false,
          is_applied: false,
          apply_error: 'timeout syncing snapshot',
          is_confirmed: false,
          confirmed_by: 0,
          ack_count: 0,
          created_at: '2026-12-10T01:00:00Z',
        },
      ],
    });

    const { container } = renderWithProviders(<VersionHistoryCard />);

    expect(await screen.findByText('v4.4.0')).toBeInTheDocument();
    expect(screen.getByText('v4.3.0')).toBeInTheDocument();
    expect(screen.getByText('3 人已确认')).toBeInTheDocument();
    expect(screen.getByText('timeout syncing snapshot')).toBeInTheDocument();

    const a11yResults = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11yResults.violations).toEqual([]);
  });
});
