import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { TunnelsPageClient } from '@/app/(main)/tunnels/page-client';
import { TunnelService } from '@/lib/services/openflare/tunnel.service';
import apiClient from '@/lib/services/core/api-client';
import en from '@/messages/en.json';

vi.mock('next/navigation', () => ({
  useRouter: () => ({ replace: vi.fn() }),
  usePathname: () => '/tunnels',
  useSearchParams: () => new URLSearchParams(),
}));

vi.mock('@/lib/services/core/api-client', () => ({
  default: { get: vi.fn(), post: vi.fn() },
}));

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

it('loads tunnel topology through the control-plane API', async () => {
  vi.mocked(apiClient.get).mockResolvedValue({
    data: { error_msg: '', data: [] },
  } as never);

  await TunnelService.getTopology();
  expect(apiClient.get).toHaveBeenLastCalledWith(
    '/api/v1/d/tunnels/topology',
    expect.objectContaining({ params: undefined }),
  );
});

it('shows tunnels and topology in the console', async () => {
  vi.spyOn(TunnelService, 'getTopology').mockResolvedValue({
    tunnels: [
      {
        id: 7,
        tunnel_id: 'tun-abc',
        name: 'office-vpc',
        description: '',
        pool_id: 1,
        pool_key: 'default',
        ha_relay_count: 2,
        preferred_transport: 'auto',
        fallback_transports: ['noise', 'websocket'],
        client_proxy_url: '',
        allowed_target_cidrs: [],
        blocked_target_cidrs: ['169.254.169.254/32'],
        max_connectors: 4,
        enabled: true,
        config_revision: 3,
        status: 'online',
        online_connectors: 2,
        active_attachments: 4,
        bound_routes_count: 1,
        auto_update_enabled: false,
        update_requested: false,
        update_channel: 'stable',
        update_tag: '',
        quarantined_at: null,
        quarantine_reason: '',
        metadata: {},
        created_at: '2026-11-23T00:00:00Z',
        updated_at: '2026-11-23T00:00:00Z',
      },
    ],
    connectors: [],
    attachments: [],
  });
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  render(
    <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
      <QueryClientProvider client={client}>
        <TunnelsPageClient />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );

  await screen.findByText('office-vpc');
  expect(
    screen.queryByRole('tab', { name: 'Relay PoPs' }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole('tab', { name: 'Relay Pools' }),
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole('tab', { name: 'Mesh Topology' }),
  ).toBeInTheDocument();
});
