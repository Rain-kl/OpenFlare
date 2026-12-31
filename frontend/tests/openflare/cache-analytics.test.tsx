import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { CacheAnalyticsView } from '@/app/(main)/cache-analytics/components/cache-analytics-view';
import { AccessLogService } from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

function renderView() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale='zh-CN' messages={messages}>
        <CacheAnalyticsView />
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('CacheAnalyticsView', () => {
  it('renders hit rate KPIs, uncached reasons, and repeated origin assets', async () => {
    const spy = vi
      .spyOn(AccessLogService, 'getCacheAnalytics')
      .mockResolvedValue({
        hours: 24,
        since: '2026-12-30T00:00:00Z',
        until: '2026-12-31T00:00:00Z',
        summary: {
          total_requests: 100,
          eligible_requests: 80,
          hit_requests: 60,
          local_hit_requests: 45,
          mesh_hit_requests: 15,
          origin_requests: 31,
          miss_requests: 20,
          uncached_eligible_requests: 0,
          bypass_requests: 10,
          total_bytes: 10240,
          hit_bytes: 7680,
          overall_hit_rate: 60,
          eligible_hit_rate: 75,
          bandwidth_hit_rate: 75,
          local_hit_share: 75,
          mesh_hit_share: 25,
        },
        uncached_reasons: [{ reason: 'shared_cache_not_declared', count: 14 }],
        repeated_origin_assets: [
          {
            host: 'cdn.example.com',
            path: '/assets/app.js',
            miss_count: 12,
            origin_bytes: 4096,
            last_reason: 'shared_cache_not_declared',
          },
        ],
      });

    renderView();

    expect(
      await screen.findByTestId('cache-analytics-overall-rate'),
    ).toHaveTextContent('60.00%');
    expect(
      screen.getByTestId('cache-analytics-eligible-rate'),
    ).toHaveTextContent('75.00%');
    expect(
      screen.getByTestId('cache-analytics-bandwidth-rate'),
    ).toHaveTextContent('75.00%');
    expect(
      screen.getByTestId('cache-analytics-origin-count'),
    ).toHaveTextContent('31 / 10');
    expect(screen.getByTestId('cache-analytics-mesh-share')).toHaveTextContent(
      '75.00% / 25.00%',
    );
    expect(
      screen.getByTestId('cache-analytics-reasons-table'),
    ).toHaveTextContent('shared_cache_not_declared');
    expect(
      screen.getByTestId('cache-analytics-reasons-table'),
    ).toHaveTextContent(
      messages.accessLogs.cacheReason.shared_cache_not_declared,
    );
    expect(
      screen.getByTestId('cache-analytics-assets-table'),
    ).toHaveTextContent('/assets/app.js');

    const user = userEvent.setup();
    await user.click(screen.getByTestId('cache-analytics-range'));
    await user.click(await screen.findByTestId('cache-analytics-range-168'));
    await waitFor(() =>
      expect(spy).toHaveBeenCalledWith({
        hours: 168,
        host: undefined,
        limit: 20,
      }),
    );
  });

  it('renders empty state when no traffic exists', async () => {
    vi.spyOn(AccessLogService, 'getCacheAnalytics').mockResolvedValue({
      hours: 24,
      since: '2026-12-30T00:00:00Z',
      until: '2026-12-31T00:00:00Z',
      summary: {
        total_requests: 0,
        eligible_requests: 0,
        hit_requests: 0,
        local_hit_requests: 0,
        mesh_hit_requests: 0,
        origin_requests: 0,
        miss_requests: 0,
        uncached_eligible_requests: 0,
        bypass_requests: 0,
        total_bytes: 0,
        hit_bytes: 0,
        overall_hit_rate: 0,
        eligible_hit_rate: 0,
        bandwidth_hit_rate: 0,
        local_hit_share: 0,
        mesh_hit_share: 0,
      },
      uncached_reasons: [],
      repeated_origin_assets: [],
    });

    renderView();
    expect(await screen.findByTestId('cache-analytics-empty')).toBeVisible();
  });
});
