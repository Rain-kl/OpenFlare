import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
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
import { getRuntimeTranslator } from '@/i18n/runtime';
import { ipProfileHref } from '@/lib/utils/ip-profile';
import { ProfileScore } from '@/app/(main)/ip-profiles/components/profile-score';
import IPProfilesPage from '@/app/(main)/ip-profiles/page';
import {
  requestHref,
  validProfileSearch,
} from '@/app/(main)/ip-profiles/components/profile-scope';
import {
  initialRequestSearch,
  requestQuery,
} from '@/app/(main)/access-logs/components/request-filters';
import {
  AccessLogService,
  type IPProfile,
  type IPProfilePage,
  type RequestSummary,
  type WAFIPGroup,
  WafService,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';
import { TooltipProvider } from '@/components/ui/tooltip';

const gate = vi.hoisted(() => ({ admin: true, demo: false }));
vi.mock('@/contexts/user-context', () => ({
  useUser: () => ({ user: { is_admin: gate.admin }, loading: false }),
}));
vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => ({
    config: { demo_mode: String(gate.demo) },
    loading: false,
  }),
}));
vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams('remote_addr=192.0.2.0%2F24'),
}));
vi.mock('@/components/data/trend-chart', () => ({
  TrendChart: ({ series }: { series: { values: number[] }[] }) => (
    <output>{JSON.stringify(series.map((s) => s.values))}</output>
  ),
}));
const t = messages.ipProfiles;
const row: IPProfile = {
  remote_addr: '192.0.2.1',
  total_requests: 19,
  success_2xx_count: 19,
  success_ratio: 1,
  bytes_received: 300,
  bytes_sent: 1200,
  last_seen_at: '2026-12-12T08:36:11Z',
  groups: [
    { id: 17, name: 'Office' },
    { id: 32, name: 'Nodes' },
  ],
  assessment: { status: 'pending', score: null, confidence: null },
};
const scored: IPProfile = {
  ...row,
  groups: [],
  remote_addr: '192.0.2.10',
  assessment: {
    status: 'scored',
    score: 0,
    confidence: 0.89,
    model_version: 'test-only',
    assessed_at: row.last_seen_at,
  },
};
const data: IPProfilePage = {
  items: [row, scored],
  since: '2026-12-11T09:01:03.001259Z',
  until: '2026-12-12T09:01:03.001259Z',
  total_ip: 3,
  page: 0,
  page_size: 2,
  has_more: true,
};
const sample: RequestSummary = {
  id: '1',
  request_id: '1'.repeat(32),
  http_method: 'GET',
  path: '/demo',
  remote_addr: row.remote_addr,
  host: 'example.test',
  status_code: 200,
  node_id: 'node',
  node_name: 'edge',
  logged_at: row.last_seen_at,
  created_at: row.last_seen_at,
  cache_status: '',
  region: '',
  user_agent: '',
  bytes_sent: 100,
  request_length: 45,
  request_time_ms: 123,
  detail_state: 'collected',
  detection_count: 2,
  detections_truncated: false,
  waf_action: 'observed',
};
function mount(page: IPProfilePage = data) {
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  const list = vi.spyOn(AccessLogService, 'ipProfiles').mockResolvedValue(page);
  const hits = vi.spyOn(AccessLogService, 'searchRequests').mockResolvedValue({
    items: [sample],
    page: 0,
    page_size: 8,
    has_more: false,
    total_record: 1,
    total_ip: 1,
  });
  const stats = vi.spyOn(AccessLogService, 'ipStats').mockResolvedValue({
    remote_addr: row.remote_addr,
    since: data.since,
    until: data.until,
    requests: 19,
    server_errors: 0,
    bytes_in: 300,
    bytes_out: 1200,
    unique_hosts: 1,
    unique_paths: 1,
    top_hosts: [{ value: 'app.example.test', requests: 19 }],
    top_paths: [{ value: '/demo', requests: 19 }],
    trend: [{ at: data.since, requests: 19, security_hits: 1 }],
    bucket_seconds: 1440,
  });
  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <MotionConfig reducedMotion='always'>
        <QueryClientProvider client={new QueryClient()}>
          <TooltipProvider>
            <IPProfilesPage />
          </TooltipProvider>
        </QueryClientProvider>
      </MotionConfig>
    </NextIntlClientProvider>,
  );
  return { list, hits, stats };
}
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  gate.admin = true;
  gate.demo = false;
});
it('abbreviates observed request counts above 10,000 without changing success rates', async () => {
  const cases = [
    [10_000, '10,000'],
    [10_001, '10k'],
    [999_949, '999.9k'],
    [999_950, '1m'],
    [1_000_000, '1m'],
    [1_286_685, '1.3m'],
    [999_949_999, '999.9m'],
    [999_950_000, '1b'],
    [1_000_000_000, '1b'],
  ] as const;
  const items = cases.map(([count], index) => ({
    ...row,
    remote_addr: `192.0.2.${index + 1}`,
    total_requests: count,
    success_ratio: 0.773,
  }));
  mount({ ...data, items, total_ip: items.length, has_more: false });

  const table = within(await screen.findByRole('region', { name: t.list }));
  for (const [index, [count, label]] of cases.entries()) {
    const address = table.getByText(items[index].remote_addr);
    const result = within(address.closest('tr')!);
    const exact = new Intl.NumberFormat('zh-CN').format(count);
    expect(result.getByText('77.3%', { exact: true })).toBeVisible();
    if (count > 10_000) {
      const abbreviation = result.getByText(label, { exact: true });
      expect(abbreviation).toBeVisible();
      expect(abbreviation.parentElement).toHaveAttribute('title', exact);
    } else {
      expect(result.getByText(`${label} /`)).toBeVisible();
    }
  }
});

it('binds risk evidence and lazily selected traffic statistics to the same exact address and cutoff', async () => {
  const user = userEvent.setup();
  const lookup = vi.spyOn(AccessLogService, 'temporal').mockResolvedValue({
    items: [],
    since: data.since,
    until: data.until,
    has_more: false,
  });
  const { list, hits, stats } = mount();
  const link = await screen.findByRole('link', {
    name: new RegExp(t.request + ' '),
  });
  expect(list).toHaveBeenCalledWith(
    expect.objectContaining({ remote_addr: '192.0.2.0/24' }),
  );
  expect(hits).toHaveBeenCalledWith(
    expect.objectContaining({
      remote_addr: row.remote_addr,
      since: data.since,
      until: data.until,
      waf_action: 'all',
    }),
  );
  expect(stats).not.toHaveBeenCalled();
  expect(screen.getByText(t.pendingHint)).toBeTruthy();
  expect(lookup).not.toHaveBeenCalled();
  await user.click(
    screen.getByRole('button', { name: messages.temporal.title }),
  );
  expect(await screen.findByText(messages.temporal.empty)).toBeVisible();
  expect(lookup).toHaveBeenCalledWith({
    remote_addr: row.remote_addr,
    since: data.since,
    until: data.until,
  });
  expect(screen.getByRole('link', { name: 'Office' })).toHaveAttribute(
    'href',
    '/ip-groups/detail?id=17',
  );
  expect(screen.getByText('Nodes')).toBeTruthy();
  const state = initialRequestSearch(
    (link.getAttribute('href') ?? '').split('?')[1],
  );
  expect(state.valid).toBe(true);
  expect(requestQuery(state.clauses, state.window, 0)).toMatchObject({
    remote_addr: row.remote_addr,
    request_id: sample.request_id,
  });
  await user.click(screen.getByRole('tab', { name: t.stats }));
  expect(await screen.findByText('app.example.test')).toBeTruthy();
  expect(stats).toHaveBeenCalledWith(
    expect.objectContaining({
      remote_addr: row.remote_addr,
      until: data.until,
      hours: 24,
    }),
  );
  await user.click(screen.getByText(scored.remote_addr));
  await waitFor(() =>
    expect(stats).toHaveBeenLastCalledWith(
      expect.objectContaining({
        remote_addr: scored.remote_addr,
        until: data.until,
      }),
    ),
  );
  await user.click(screen.getByRole('tab', { name: t.portrait }));
  expect(await screen.findByText('89%')).toBeTruthy();
  expect(screen.getAllByText('0')).toHaveLength(2);
  expect(screen.queryByText(t.pendingHint)).toBeNull();
  expect(screen.queryByText('Office')).toBeNull();
});
it('shows scan intensity only for the selected assessment and keeps the episode count separate', async () => {
  const user = userEvent.setup();
  mount({
    ...data,
    items: [
      {
        ...row,
        assessment: {
          ...scored.assessment,
          episodes: 2,
          eligible: 500,
          observed: 500,
          mixed_traffic: true,
          signals: [
            {
              category: 'recon_probing',
              taxonomy: 'T1595',
              points: 72,
              episodes: 2,
              events: 500,
              targets: 11,
              last_seen: '2026-12-13T12:00:00Z',
            },
          ],
          window_truncated: true,
          score: 72,
        },
      },
      scored,
    ],
  });
  expect(
    await screen.findByText(t.signalCategories.recon_probing),
  ).toBeVisible();
  expect(screen.getByText('T1595')).toBeVisible();
  expect(screen.getByText('+72')).toBeVisible();
  expect(screen.getByText(t.mixedTraffic)).toBeVisible();
  const basis = t.basis
    .replace('{eligible}', '500')
    .replace('{observed}', '500')
    .replace('{episodes}', '2');
  expect(screen.getByText(basis)).toBeVisible();
  expect(
    screen.getByText(
      t.signalSummary.replace('{episodes}', '2').replace('{events}', '500'),
    ),
  ).toBeVisible();
  expect(
    screen.getByText(t.signalTargets.replace('{targets}', '11')),
  ).toBeVisible();
  expect(screen.getByText(t.limited)).toBeVisible();
  await user.click(screen.getByText(scored.remote_addr));
  expect(screen.queryByText(t.signalCategories.recon_probing)).toBeNull();
  expect(screen.queryByText(t.mixedTraffic)).toBeNull();
  expect(screen.queryByText(t.limited)).toBeNull();
});
it('freezes page cutoffs, rejects malformed CIDR without broadening and starts a fresh result set', async () => {
  const user = userEvent.setup();
  const { list } = mount();
  await user.click(
    await screen.findByRole('button', { name: messages.requestDesk.next }),
  );
  await waitFor(() =>
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({ p: 1, until: data.until }),
    ),
  );
  const search = screen.getByPlaceholderText(t.search);
  await user.clear(search);
  await user.type(search, '192.0.2.1/34{Enter}');
  expect(await screen.findByText(t.invalid)).toBeTruthy();
  expect(list).toHaveBeenCalledTimes(2);
  await user.clear(search);
  await user.type(search, '2001:db8::/48{Enter}');
  await waitFor(() =>
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        remote_addr: '2001:db8::/48',
        p: 0,
        until: undefined,
      }),
    ),
  );
});
it('appends on a list-root intersection, preserves earlier rows on failure, and stops on the last page', async () => {
  let intersect = () => {};
  let root: Element | Document | null | undefined;
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(
        cb: (entries: { isIntersecting: boolean }[]) => void,
        options?: IntersectionObserverInit,
      ) {
        root = options?.root;
        intersect = () => cb([{ isIntersecting: true }]);
      }
      observe() {}
      disconnect() {}
    },
  );
  const user = userEvent.setup();
  const { list } = mount();
  await screen.findByRole('button', {
    name: t.open.replace('{ip}', row.remote_addr),
  });
  expect(root).toBe(screen.getByRole('region', { name: t.list }));
  expect(
    screen.queryByRole('button', { name: messages.requestDesk.next }),
  ).toBeNull();
  list.mockRejectedValueOnce(new Error('temporary'));
  act(() => intersect());
  await screen.findByText(t.failed);
  expect(screen.getByText(scored.remote_addr)).toBeVisible();
  const nextIp = '2001:db8::a';
  list.mockResolvedValueOnce({
    ...data,
    page: 1,
    has_more: false,
    items: [scored, { ...row, remote_addr: nextIp }],
  });
  await user.click(
    screen.getByText(getRuntimeTranslator('zh-CN')('retry_b8784c8d')),
  );
  expect(await screen.findByText(nextIp)).toBeVisible();
  expect(screen.getAllByText(scored.remote_addr)).toHaveLength(1);
  expect(list.mock.calls.map(([q]) => [q.p, q.until, q.page_size])).toEqual([
    [0, undefined, 50],
    [1, data.until, 50],
    [1, data.until, 50],
  ]);
});

it('keeps exact IPv6, action and UTC microseconds when drilling down', () => {
  const ip = '2001:db8::12';
  const link = requestHref({
    row: { ...row, remote_addr: ip },
    hours: 24,
    since: data.since,
    until: data.until,
    action: 'blocked',
  });
  const q = initialRequestSearch(link.split('?')[1]);
  expect(q.valid).toBe(true);
  expect(requestQuery(q.clauses, q.window, 0)).toMatchObject({
    remote_addr: ip,
    since: data.since,
    until: data.until,
    waf_action: 'blocked',
  });
  expect(validProfileSearch('::ffff:192.0.2.1/120')).toBe(true);
  expect(validProfileSearch('2001:db8::1/129')).toBe(false);
  expect(validProfileSearch('192.0.2.1:443')).toBe(false);
});

it.each([
  [false, false],
  [true, true],
])(
  'avoids loading any profile data outside the active administrator view (%s, %s)',
  async (admin, demo) => {
    gate.admin = admin;
    gate.demo = demo;
    const { list, hits, stats } = mount();
    expect(
      await screen.findByText(messages.auth.requireAuth.accessDenied),
    ).toBeTruthy();
    expect(list).not.toHaveBeenCalled();
    expect(hits).not.toHaveBeenCalled();
    expect(stats).not.toHaveBeenCalled();
  },
);
it('opens and closes a mobile detail sheet without losing a filtered page', async () => {
  vi.stubGlobal('innerWidth', 390);
  const user = userEvent.setup();
  const { list } = mount();
  await user.click(await screen.findByText(scored.remote_addr));
  expect(await screen.findByRole('dialog')).toBeTruthy();
  await user.keyboard('{Escape}');
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(screen.getByDisplayValue('192.0.2.0/24')).toBeTruthy();
  expect(list).toHaveBeenCalledTimes(1);
});

it('anchors a historical profile link across a microsecond rollover without turning invalid observations into a broad query', () => {
  expect(ipProfileHref('192.0.2.1', '2026-12-01T23:59:59.999999Z')).toBe(
    '/ip-profiles?remote_addr=192.0.2.1&until=2026-12-02T00%3A00%3A00.000000Z',
  );
  expect(ipProfileHref('192.0.2.1/24', row.last_seen_at)).toBeNull();
  expect(ipProfileHref('', row.last_seen_at)).toBeNull();
  expect(ipProfileHref('192.0.2.1', 'invalid')).toBeNull();
});

it.each([
  ['scored', 0, 'text-success'],
  ['scored', 29, 'text-success'],
  ['scored', 30, 'text-info'],
  ['scored', 60, 'text-info'],
  ['scored', 61, 'text-orange-700'],
  ['scored', 75, 'text-orange-700'],
  ['scored', 76, 'text-destructive'],
  ['scored', 100, 'text-destructive'],
  ['pending', null, 'text-muted-foreground'],
  ['insufficient', null, 'text-muted-foreground'],
  ['unavailable', null, 'text-muted-foreground'],
] as const)(
  'renders the numeric risk band for %s %s',
  (status, score, color) => {
    render(
      <NextIntlClientProvider locale='zh-CN' timeZone='UTC' messages={messages}>
        <ProfileScore assessment={{ status, score, confidence: null }} />
      </NextIntlClientProvider>,
    );
    const number = screen.getByText(String(score ?? -1));
    expect(number).toHaveClass(color);
    expect(screen.queryByText(t.scored)).toBeNull();
    if (status !== 'scored') expect(number).toHaveAttribute('title', t[status]);
  },
);

it('quickly adds and removes an observed IP from manual IP groups inline without leaving IP profiles', async () => {
  const user = userEvent.setup();
  const manualGroup: WAFIPGroup = {
    id: 91,
    name: '黑名单',
    type: 'manual',
    enabled: true,
    ip_list: [],
    auto_config: {},
    ext_ips: [],
    subscription_url: '',
    subscription_format: 'text',
    subscription_mapping_rule: '',
    sync_interval_minutes: 1440,
    last_sync_status: '',
    last_sync_message: '',
    referenced_by_rule_count: 1,
    created_at: '2026-12-12T00:00:00Z',
    updated_at: '2026-12-12T00:00:00Z',
  };
  const existingManualGroup: WAFIPGroup = {
    ...manualGroup,
    id: 17,
    name: 'Office',
    ip_list: [row.remote_addr],
  };
  let groupsState: WAFIPGroup[] = [existingManualGroup, manualGroup];
  const listGroups = vi
    .spyOn(WafService, 'listIPGroups')
    .mockImplementation(async () => groupsState);
  const updateGroup = vi
    .spyOn(WafService, 'updateIPGroup')
    .mockImplementation(async (id, payload) => {
      const next = groupsState.map((item) =>
        item.id === id ? { ...item, ip_list: payload.ip_list } : item,
      );
      groupsState = next;
      return next.find((item) => item.id === id)!;
    });

  const { list } = mount();
  const toggle = await screen.findByTestId('ip-profile-quick-add-toggle');
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  expect(listGroups).not.toHaveBeenCalled();

  await user.click(toggle);
  expect(toggle).toHaveAttribute('aria-expanded', 'true');
  const panel = await screen.findByTestId('ip-profile-quick-add-panel');
  expect(listGroups).toHaveBeenCalledTimes(1);

  await user.click(within(panel).getByTestId('ip-group-quick-select'));
  await user.click(screen.getByTestId('ip-group-option-91'));
  await user.click(within(panel).getByTestId('ip-group-quick-submit'));

  await waitFor(() =>
    expect(updateGroup).toHaveBeenCalledWith(
      91,
      expect.objectContaining({
        name: '黑名单',
        type: 'manual',
        ip_list: [row.remote_addr],
      }),
    ),
  );
  await waitFor(() => expect(list).toHaveBeenCalledTimes(2));

  await user.click(within(panel).getByTestId('ip-group-remove-17'));
  await waitFor(() =>
    expect(updateGroup).toHaveBeenCalledWith(
      17,
      expect.objectContaining({
        name: 'Office',
        ip_list: [],
      }),
    ),
  );
});
