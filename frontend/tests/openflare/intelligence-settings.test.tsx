import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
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

it('shows worker-backed progress, task controls on left card, and global switches on right card', async () => {
  const trend = vi
    .spyOn(AccessLogService, 'assessmentTrend')
    .mockResolvedValue([]);
  const t = messages.intelligence;
  const user = userEvent.setup();
  const data: IntelligenceStatus = {
    enabled: true,
    paused: false,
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
        score: 78,
        observed: 17,
        eligible: 15,
        episodes: 2,
        mixed_traffic: true,
        signals: [
          {
            category: 'recon_probing',
            taxonomy: 'T1595',
            points: 78,
            episodes: 2,
            events: 15,
          },
        ],
        model_version: 'threat-posture/v1',
        assessed_at: '2026-12-12T08:36:11Z',
        last_hit: '2026-12-12T08:35:11Z',
      },
    ],
  };
  vi.spyOn(AccessLogService, 'intelligence').mockImplementation(async () => ({
    ...data,
  }));
  const pause = vi
    .spyOn(AccessLogService, 'pauseIntelligence')
    .mockImplementation(async () => {
      data.paused = true;
      data.processing = false;
      data.rate = 0;
      data.eta_seconds = null;
    });
  const start = vi
    .spyOn(AccessLogService, 'startIntelligence')
    .mockImplementation(async () => {
      data.paused = false;
      data.processing = true;
      data.rate = 2;
      data.eta_seconds = 30;
    });
  const replay = vi
    .spyOn(AccessLogService, 'replayIntelligence')
    .mockImplementation(async () => {
      data.paused = false;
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
  expect(
    screen.getByText(messages.ipProfiles.signalCategories.recon_probing),
  ).toBeVisible();
  expect(screen.getByText(messages.ipProfiles.mixedTraffic)).toBeVisible();
  expect(await screen.findByText(t.trendEmpty)).toBeVisible();

  await user.click(
    screen.getByRole('button', {
      name: messages.requestDesk.hours.replace('{n}', '6'),
      pressed: false,
    }),
  );
  await waitFor(() => expect(trend).toHaveBeenLastCalledWith(6));

  // Task controls live in left Analysis card, not right Global settings card.
  const leftHeading = screen.getByText(t.analysis);
  const leftCard =
    leftHeading.closest<HTMLElement>('[data-slot="card"]') ?? document.body;
  const startBtn = within(leftCard).getByRole('button', { name: t.start });
  const pauseBtn = within(leftCard).getByRole('button', { name: t.pause });
  const rerunBtn = within(leftCard).getByRole('button', { name: t.replay });
  expect(startBtn).toBeDisabled();
  expect(rerunBtn).toBeDisabled();
  expect(pauseBtn).toBeEnabled();

  // Pause retains breakpoint and unlocks Start & Replay.
  await user.click(pauseBtn);
  expect(pause).toHaveBeenCalledTimes(1);
  await screen.findByText(t.paused);
  expect(pauseBtn).toBeDisabled();
  expect(startBtn).toBeEnabled();
  expect(rerunBtn).toBeEnabled();

  // Resume via Start calls startIntelligence and restores processing.
  await user.click(startBtn);
  expect(start).toHaveBeenCalledTimes(1);
  await screen.findByText(t.processing);
  expect(startBtn).toBeDisabled();
  expect(rerunBtn).toBeDisabled();

  // Idle -> Replay transitions cleanly to Queued.
  data.processing = false;
  await user.click(
    screen.getByRole('button', { name: messages.requestDesk.refresh }),
  );
  await waitFor(() => expect(rerunBtn).toBeEnabled());
  await user.click(rerunBtn);
  await screen.findByText(t.queued);
  expect(replay).toHaveBeenCalledTimes(1);

  // Error handling on pause failure renders localized alert.
  data.replaying = false;
  pause.mockRejectedValueOnce(new Error('conflict'));
  await user.click(
    screen.getByRole('button', { name: messages.requestDesk.refresh }),
  );
  await waitFor(() => expect(pauseBtn).toBeEnabled());
  await user.click(pauseBtn);
  expect(await within(leftCard).findByRole('alert')).toHaveTextContent(
    t.pauseError,
  );

  // Global switches on right card decouple master kill switch from batch actions.
  const engine = screen.getByRole('switch', { name: t.enabled });
  await user.click(engine);
  await waitFor(() =>
    expect(engine.getAttribute('aria-checked')).toBe('false'),
  );
  expect(save).toHaveBeenCalledWith(
    'intelligence_engine_enabled',
    expect.objectContaining({ value: 'false' }),
  );
  await waitFor(() => {
    expect(startBtn).toBeDisabled();
    expect(pauseBtn).toBeDisabled();
    expect(rerunBtn).toBeDisabled();
  });

  const capture = screen.getByRole('switch', { name: t.capture });
  await user.click(capture);
  expect(await screen.findByText(t.saveError)).toBeVisible();
  expect(capture.getAttribute('aria-checked')).toBe('false');
});
