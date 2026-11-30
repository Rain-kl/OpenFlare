import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { OpenFlareOpsSettings } from '@/app/(main)/admin/settings/components/openflare-ops';
import {
  NodeService,
  OptionService,
  StatusService,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

vi.mock('@/lib/services/openflare', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/lib/services/openflare')>();
  return {
    ...actual,
    OptionService: {
      list: vi.fn(),
      updateBatch: vi.fn(),
      lookupGeoIP: vi.fn(),
    },
    StatusService: {
      getPublicStatus: vi.fn(),
    },
    NodeService: {
      getBootstrapToken: vi.fn(),
      rotateBootstrapToken: vi.fn(),
    },
    UptimeKumaService: {
      sync: vi.fn(),
    },
  };
});

function renderOpsSettings(ui: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
  const rendered = render(
    <QueryClientProvider client={queryClient}>
      <NextIntlClientProvider locale='zh-CN' messages={zhCN}>
        {ui}
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
  return { ...rendered, invalidateSpy };
}

describe('OpenFlareOpsSettings network quality switch', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(OptionService.list).mockResolvedValue([]);
    vi.mocked(OptionService.updateBatch).mockResolvedValue(undefined);
    vi.mocked(StatusService.getPublicStatus).mockResolvedValue({
      server_address: 'https://panel.example.com',
      version: '1.0.0',
      start_time: 0,
      system_name: 'OpenFlare',
    });
    vi.mocked(NodeService.getBootstrapToken).mockResolvedValue({
      discovery_token: 'tok-test',
    });
  });

  it('places the network quality switch card directly above Pages hosting, defaults to off, and invalidates public config on save', async () => {
    const user = userEvent.setup();
    const { invalidateSpy } = renderOpsSettings(<OpenFlareOpsSettings />);

    const nqHeading = await screen.findByText(
      zhCN.openflareOps.networkQuality.title,
    );
    const pagesHeading = screen.getByText(zhCN.openflareOps.pages.title);

    expect(
      Boolean(
        nqHeading.compareDocumentPosition(pagesHeading) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    const toggle = screen.getByRole('switch', {
      name: zhCN.openflareOps.networkQuality.enabled,
    });
    expect(toggle).toHaveAttribute('aria-checked', 'false');

    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-checked', 'true');

    const nqCard =
      nqHeading.closest('[data-slot="card"]') ??
      nqHeading.parentElement?.parentElement?.parentElement;
    expect(nqCard).not.toBeNull();
    const saveBtn = within(nqCard as HTMLElement).getByRole('button', {
      name: zhCN.openflareOps.save,
    });
    await user.click(saveBtn);

    await waitFor(() => {
      expect(OptionService.updateBatch).toHaveBeenCalledWith([
        { key: 'network_quality_enabled', value: 'true' },
      ]);
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['public-config'],
    });
  });
});
