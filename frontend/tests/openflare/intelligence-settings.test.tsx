import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MotionConfig } from 'motion/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';
import IntelligenceSettingsPage from '@/app/(main)/intelligence-settings/page';
import { AdminSystemConfigService } from '@/lib/services/admin';
import {
  AccessLogService,
  type IntelligenceStatus,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

vi.mock('@/contexts/user-context', () => ({
  useUser: () => ({ user: { is_admin: true }, loading: false }),
}));
vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => ({ config: { demo_mode: 'false' }, loading: false }),
}));
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it('shows replay progress and refreshes only after the selected global policy is saved', async () => {
  const trend = vi
    .spyOn(AccessLogService, 'assessmentTrend')
    .mockResolvedValue([]);
  const t = messages.intelligence;
  const user = userEvent.setup();
  const data: IntelligenceStatus = {
    enabled: true,
    capture: false,
    retention_days: 3,
    detector_running: true,
    scorer_running: true,
    processing: true,
    failed: false,
    processed: 20,
    total: 80,
    rate: 2,
    eta_seconds: 30,
    database: 'sqlite',
    tables: ['of_node_access_logs'],
    findings: [
      {
        remote_addr: '192.0.2.1',
        score: 5,
        observed: 17,
        eligible: 15,
        episodes: 5,
        model_version: 'independent-episodes/v1',
        assessed_at: '2026-12-12T08:36:11Z',
        last_hit: '2026-12-12T08:35:11Z',
      },
    ],
  };
  vi.spyOn(AccessLogService, 'intelligence').mockImplementation(async () => ({
    ...data,
  }));
  const replay = vi
    .spyOn(AccessLogService, 'replayIntelligence')
    .mockImplementation(async () => {
      data.replaying = true;
      data.replay_at = '2026-12-13T12:00:00Z';
      data.processed = 0;
      data.total = 0;
    });
  vi.spyOn(AdminSystemConfigService, 'getSystemConfig').mockImplementation(
    async (key) => ({
      key,
      value: '',
      visibility: 0,
      type: 'business',
      description: key,
      created_at: '',
      updated_at: '',
    }),
  );
  const save = vi
    .spyOn(AdminSystemConfigService, 'updateSystemConfig')
    .mockImplementation(async (key, request) => {
      if (key === 'intelligence_engine_enabled')
        data.enabled = request.value === 'true';
      else throw new Error('write failed');
    });
  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <MotionConfig reducedMotion='always'>
        <QueryClientProvider client={new QueryClient()}>
          <IntelligenceSettingsPage />
        </QueryClientProvider>
      </MotionConfig>
    </NextIntlClientProvider>,
  );
  expect(
    (await screen.findByRole('progressbar')).getAttribute('aria-valuenow'),
  ).toBe('25');
  expect(
    screen.getByRole('link', { name: '192.0.2.1' }).getAttribute('href'),
  ).toBe('/ip-profiles?remote_addr=192.0.2.1&hours=720');
  expect(await screen.findByText(t.trendEmpty)).toBeVisible();
  await user.click(
    screen.getByRole('button', {
      name: messages.requestDesk.hours.replace('{n}', '6'),
      pressed: false,
    }),
  );
  await waitFor(() => expect(trend).toHaveBeenLastCalledWith(6));
  const rerun = screen.getByRole('button', { name: t.replay });
  expect(rerun.hasAttribute('disabled')).toBe(true);
  data.processing = false;
  await user.click(
    screen.getByRole('button', { name: messages.requestDesk.refresh }),
  );
  await waitFor(() => expect(rerun.hasAttribute('disabled')).toBe(false));
  await user.click(rerun);
  await screen.findByText(t.queued);
  await user.click(screen.getByRole('button', { name: t.replaying }));
  expect(replay).toHaveBeenCalledTimes(1);
  const engine = screen.getByRole('switch', { name: t.enabled });
  await user.click(engine);
  await waitFor(() =>
    expect(engine.getAttribute('aria-checked')).toBe('false'),
  );
  expect(save).toHaveBeenCalledWith(
    'intelligence_engine_enabled',
    expect.objectContaining({ value: 'false' }),
  );
  const capture = screen.getByRole('switch', { name: t.capture });
  await user.click(capture);
  expect(await screen.findByRole('alert')).toBeTruthy();
  expect(save).toHaveBeenLastCalledWith(
    'request_detail_capture_enabled',
    expect.objectContaining({ value: 'true' }),
  );
  expect(capture.getAttribute('aria-checked')).toBe('false');
});
