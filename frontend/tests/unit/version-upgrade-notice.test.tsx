import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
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
  getPendingUpgradeNoticesMock,
  confirmUpgradeNoticesMock,
  getVersionUpgradesMock,
} = vi.hoisted(() => ({
  useUserMock: vi.fn(),
  usePublicConfigMock: vi.fn(),
  getPendingUpgradeNoticesMock: vi.fn(),
  confirmUpgradeNoticesMock: vi.fn(),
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
    adminStatus: {
      getPendingUpgradeNotices: (...args: unknown[]) =>
        getPendingUpgradeNoticesMock(...args),
      confirmUpgradeNotices: (...args: unknown[]) =>
        confirmUpgradeNoticesMock(...args),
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
    getPendingUpgradeNoticesMock.mockResolvedValue({
      current_version: '4.3.0',
      from_version: '4.1.0',
      notices: [
        {
          version: '4.2.0',
          title: 'OpenFlare 4.2.0',
          summary: 'SmartDNS release',
          applied_at: '2026-12-10T01:00:00Z',
        },
        {
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Edge compute and mesh release',
          applied_at: '2026-12-10T01:00:05Z',
        },
      ],
    });
    confirmUpgradeNoticesMock.mockResolvedValue(undefined);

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
      expect(confirmUpgradeNoticesMock).toHaveBeenCalledWith({
        versions: ['4.2.0', '4.3.0'],
      });
    });
  });

  it('supports remind-later dismissal without confirming in DB and retries on confirmation failure', async () => {
    const user = userEvent.setup();
    getPendingUpgradeNoticesMock.mockResolvedValue({
      current_version: '4.3.0',
      from_version: '4.2.0',
      notices: [
        {
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Release notes',
        },
      ],
    });

    const { unmount } = renderWithProviders(<VersionNoticeModal />);
    expect(await screen.findByText('平台已升级至 v4.3.0')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '稍后提醒' }));
    await waitFor(() => {
      expect(screen.queryByText('平台已升级至 v4.3.0')).not.toBeInTheDocument();
    });
    expect(confirmUpgradeNoticesMock).not.toHaveBeenCalled();
    unmount();

    confirmUpgradeNoticesMock.mockRejectedValueOnce(
      new Error('network timeout'),
    );
    confirmUpgradeNoticesMock.mockResolvedValueOnce(undefined);

    renderWithProviders(<VersionNoticeModal />);
    const confirmButton = await screen.findByRole('button', {
      name: '确认升级结果',
    });
    await user.click(confirmButton);
    expect(await screen.findByText(/network timeout/)).toBeInTheDocument();

    await user.click(confirmButton);
    await waitFor(() => {
      expect(confirmUpgradeNoticesMock).toHaveBeenCalledTimes(2);
    });
  });

  it('skips querying pending notices for non-admin users or demo mode', () => {
    useUserMock.mockReturnValue({
      user: { id: '2', username: 'member', is_admin: false },
      loading: false,
    });
    renderWithProviders(<VersionNoticeModal />);
    expect(getPendingUpgradeNoticesMock).not.toHaveBeenCalled();

    useUserMock.mockReturnValue({
      user: { id: '1', username: 'admin', is_admin: true },
      loading: false,
    });
    usePublicConfigMock.mockReturnValue({
      config: { demo_mode: 'true' },
      loading: false,
    });
    renderWithProviders(<VersionNoticeModal />);
    expect(getPendingUpgradeNoticesMock).not.toHaveBeenCalled();
  });

  it('shows release notes and upgrade time without exposing internal statuses', async () => {
    const user = userEvent.setup();
    getVersionUpgradesMock.mockResolvedValue({
      current_version: '4.3.0',
      build_version: 'v4.3.0',
      build_time: '2026-12-10T01:00:00Z',
      items: [
        {
          id: 2,
          version: '4.3.0',
          title: 'OpenFlare 4.3.0',
          summary: 'Compute release',
          is_applied: false,
          apply_error: 'timeout syncing snapshot',
          is_confirmed: false,
          confirmed_by: 0,
          created_at: '2026-12-10T01:05:00Z',
        },
        {
          id: 1,
          version: '4.2.0',
          title: 'OpenFlare 4.2.0',
          summary: 'SmartDNS release',
          is_applied: true,
          applied_at: '2026-12-10T01:00:00Z',
          apply_error: '',
          is_confirmed: true,
          confirmed_by: 1,
          confirmed_at: '2026-12-10T01:01:00Z',
          created_at: '2026-12-10T01:00:00Z',
        },
      ],
    });

    const { container } = renderWithProviders(<VersionHistoryCard />);

    expect(await screen.findByText('v4.3.0')).toBeInTheDocument();
    expect(screen.getByText('v4.2.0')).toBeInTheDocument();
    const region = screen.getByRole('region', { name: '平台版本升级记录' });
    expect(
      within(region)
        .getAllByRole('columnheader')
        .map((column) => column.textContent),
    ).toEqual(['版本号', '更新说明', '升级时间']);
    expect(within(region).getByText('Compute release')).toBeInTheDocument();
    expect(within(region).getByText('SmartDNS release')).toBeInTheDocument();
    const [, pending, applied] = within(region).getAllByRole('row');
    expect(within(pending).getByText('-')).toBeInTheDocument();
    expect(applied.querySelector('time')).toHaveAttribute(
      'datetime',
      '2026-12-10T01:00:00Z',
    );
    expect(
      screen.queryByText('timeout syncing snapshot'),
    ).not.toBeInTheDocument();
    await user.tab();
    expect(screen.getByRole('button', { name: '刷新' })).toHaveFocus();
    await user.tab();
    expect(region).toHaveFocus();
    await user.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() =>
      expect(getVersionUpgradesMock).toHaveBeenCalledTimes(2),
    );

    const a11yResults = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11yResults.violations).toEqual([]);
  });
});
