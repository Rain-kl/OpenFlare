import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { NodeExecPageClient } from '@/app/(main)/nodes/exec/page-client';
import { ExecService, NodeService } from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

const { usePublicConfigMock } = vi.hoisted(() => ({
  usePublicConfigMock: vi.fn(),
}));

vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => usePublicConfigMock(),
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/lib/services/openflare')>();
  return {
    ...actual,
    ExecService: {
      getStatus: vi.fn(),
      listTasks: vi.fn(),
      getTask: vi.fn(),
      runCommand: vi.fn(),
      deleteTask: vi.fn(),
    },
    NodeService: {
      listNodes: vi.fn(),
    },
  };
});

function renderWithProviders(ui: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <NextIntlClientProvider locale='zh-CN' messages={zhCN}>
        {ui}
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
}

describe('NodeExecPageClient', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    usePublicConfigMock.mockReturnValue({
      config: { demo_mode: 'false' },
      loading: false,
      error: null,
    });
    vi.mocked(ExecService.getStatus).mockResolvedValue({
      enabled: false,
      demo_mode: false,
    });
    vi.mocked(ExecService.listTasks).mockResolvedValue([]);
    vi.mocked(NodeService.listNodes).mockResolvedValue([]);
  });

  it('renders disabled state aligned with network quality matrix and avoids node/history requests when webshell is off', async () => {
    const user = userEvent.setup();
    renderWithProviders(<NodeExecPageClient />);

    await waitFor(() => {
      expect(
        screen.getByText(zhCN.nodeExec.disabled.title),
      ).toBeInTheDocument();
    });

    expect(
      screen.getByText(zhCN.nodeExec.disabled.description),
    ).toBeInTheDocument();
    expect(screen.getByText('enable_webshell: true')).toBeInTheDocument();
    expect(screen.getByText('ENABLE_WEBSHELL=true')).toBeInTheDocument();
    expect(
      screen.getByText(zhCN.nodeExec.disabled.restartNote),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(zhCN.nodeExec.disabled.demoModeNote),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText(zhCN.nodeExec.composer.title),
    ).not.toBeInTheDocument();
    expect(NodeService.listNodes).not.toHaveBeenCalled();
    expect(ExecService.listTasks).not.toHaveBeenCalled();

    const recheckBtn = screen.getByRole('button', {
      name: zhCN.nodeExec.disabled.recheck,
    });
    await user.click(recheckBtn);
    await waitFor(() => {
      expect(ExecService.getStatus).toHaveBeenCalledTimes(2);
    });
  });

  it('shows demo mode explanation and skips status/node/history API calls in demo mode', () => {
    usePublicConfigMock.mockReturnValue({
      config: { demo_mode: 'true' },
      loading: false,
      error: null,
    });

    renderWithProviders(<NodeExecPageClient />);

    expect(screen.getByText(zhCN.nodeExec.disabled.title)).toBeInTheDocument();
    expect(
      screen.getByText(zhCN.nodeExec.disabled.demoModeNote),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: zhCN.nodeExec.disabled.recheck }),
    ).not.toBeInTheDocument();
    expect(ExecService.getStatus).not.toHaveBeenCalled();
    expect(NodeService.listNodes).not.toHaveBeenCalled();
    expect(ExecService.listTasks).not.toHaveBeenCalled();
  });

  it('renders error state with retry when status check fails', async () => {
    const user = userEvent.setup();
    vi.mocked(ExecService.getStatus)
      .mockRejectedValueOnce(new Error('network error'))
      .mockResolvedValueOnce({ enabled: false, demo_mode: false });

    renderWithProviders(<NodeExecPageClient />);

    await waitFor(() => {
      expect(screen.getByText('network error')).toBeInTheDocument();
    });

    await user.click(
      screen.getByRole('button', { name: zhCN.runtime.retry_b8784c8d }),
    );

    await waitFor(() => {
      expect(
        screen.getByText(zhCN.nodeExec.disabled.title),
      ).toBeInTheDocument();
    });
  });

  it('renders command composer and Redis-backed history when webshell is enabled', async () => {
    vi.mocked(ExecService.getStatus).mockResolvedValue({
      enabled: true,
      demo_mode: false,
    });

    renderWithProviders(<NodeExecPageClient />);

    await waitFor(() => {
      expect(
        screen.getByText(zhCN.nodeExec.composer.title),
      ).toBeInTheDocument();
    });
    expect(screen.getByText(zhCN.nodeExec.history.title)).toBeInTheDocument();
    expect(NodeService.listNodes).toHaveBeenCalledTimes(1);
    expect(ExecService.listTasks).toHaveBeenCalledWith(20);
  });
});
