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
import {
  expression,
  initialRequestSearch,
  parseSearch,
  requestQuery,
} from '@/app/(main)/access-logs/components/request-filters';
import { RequestWorkbench } from '@/app/(main)/access-logs/components/request-workbench';
import { getRuntimeTranslator } from '@/i18n/runtime';
import {
  AccessLogService,
  NodeService,
  type NodeItem,
  type RequestSummary,
  type RequestPage,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

const t = messages.requestDesk;
const id = '1'.repeat(32);
const other = '2'.repeat(32);
const event = '3'.repeat(32);
const sample: RequestSummary = {
  id: '1',
  request_id: id,
  site_route_id: '18',
  http_method: 'GET',
  path: '/demo',
  remote_addr: '192.0.2.1',
  host: 'example.org',
  status_code: 200,
  node_id: 'n1',
  node_name: 'edge-a',
  logged_at: '2026-12-10T15:00:00Z',
  created_at: '2026-12-10T15:00:05Z',
  cache_status: 'HIT',
  region: '',
  user_agent: '',
  bytes_sent: 100,
  request_length: 45,
  request_time_ms: 123,
  detail_state: 'collected',
  detection_count: 1,
  detections_truncated: false,
  waf_action: 'observed',
};
const page: RequestPage = {
  items: [
    sample,
    {
      ...sample,
      id: '2',
      request_id: other,
      path: '/two',
      status_code: 502,
      failure: { reason: 'origin_dns', origin: 'c1:10881', attempts: 2 },
      cache_status: 'MISS',
      detail_state: 'disabled',
    },
  ],
  total_record: 100,
  total_ip: 2,
  page: 0,
  page_size: 50,
  has_more: true,
  trend: [{ at: sample.logged_at, requests: 100, security_hits: 80 }],
};
function mount(initial = '') {
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  const client = new QueryClient();
  render(
    <NextIntlClientProvider locale='zh-CN' timeZone='UTC' messages={messages}>
      <MotionConfig reducedMotion='always'>
        <QueryClientProvider client={client}>
          <RequestWorkbench initial={initial} />
        </QueryClientProvider>
      </MotionConfig>
    </NextIntlClientProvider>,
  );
  return client;
}
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('round-trips literal field values, rejects ambiguous input, and honors a fixed drill-down window', () => {
  const clauses = {
    path: '/demo AND a "b"',
    remote_addr: '2001:db8::2',
    status_code: '200',
  };
  expect(parseSearch(expression(clauses))).toEqual(clauses);
  for (const value of [
    'host:x AND host:y',
    'path:/demo?secret',
    'rule_id:0',
    'request_id:' + '0'.repeat(32),
    'event_id:bad',
    'waf_action:unknown',
    'host:demo AND',
    'wrong:v',
    'path:"unterminated',
  ])
    expect(parseSearch(value)).toBeNull();
  const init = initialRequestSearch('event_id=' + event);
  expect(requestQuery(init.clauses, init.window, 0)).not.toHaveProperty(
    'since',
  );
  const fixed = initialRequestSearch(
    'since=2026-12-10T15:00:00Z&until=2026-12-10T15:00:05Z&remote_addr=192.0.2.1&waf_action=all',
  );
  expect(requestQuery(fixed.clauses, fixed.window, 0)).toMatchObject({
    since: '2026-12-10T15:00:00Z',
    until: '2026-12-10T15:00:05Z',
    remote_addr: '192.0.2.1',
    waf_action: 'all',
  });
  expect(initialRequestSearch('request_id=a').valid).toBe(false);
  expect(initialRequestSearch('since=2026-12-10T15:00:00Z').valid).toBe(false);

  const serverErrors = initialRequestSearch(
    'node_id=n1&status_class=5xx&since=2026-12-10T15:00:00Z&until=2026-12-11T15:00:00Z',
  );
  expect(serverErrors.valid).toBe(true);
  const serverErrorQuery = requestQuery(
    serverErrors.clauses,
    serverErrors.window,
    0,
  );
  expect(serverErrorQuery).toMatchObject({
    node_id: 'n1',
    status_class: '5xx',
    since: '2026-12-10T15:00:00Z',
    until: '2026-12-11T15:00:00Z',
  });
  expect(serverErrorQuery).not.toHaveProperty('status_code');
  expect(parseSearch('status_class:5xx')).toEqual({ status_class: '5xx' });
  expect(parseSearch('status_class:9xx')).toBeNull();
  expect(parseSearch('status_code:5xx')).toBeNull();
  expect(parseSearch('status_code:502 AND status_class:5xx')).toBeNull();
  expect(initialRequestSearch('status_code=502&status_class=5xx').valid).toBe(
    false,
  );
});

it('keeps rows collapsed until selected and loads protected details only on demand', async () => {
  const user = userEvent.setup();
  const search = vi
    .spyOn(AccessLogService, 'searchRequests')
    .mockImplementation(async (q) =>
      q?.request_id
        ? {
            ...page,
            items: [
              {
                ...sample,
                request_id: q.request_id,
                detail_state: q.request_id === id ? 'collected' : 'disabled',
                decision: {
                  actual_action: 'pass',
                  display_score: 42.126,
                  raw_units: 28,
                  raw_block_boundary: 70,
                  family_contributions: [{ family_id: 'file.lfi', units: 28 }],
                },
                detections: [
                  {
                    event_id: event,
                    ordinal: 0,
                    flow_id: '4',
                    flow_node_id: 'n',
                    reason: 'attack_protection',
                    rule_id: 11151,
                    rule_level: 'balanced',
                  },
                ],
              },
            ],
          }
        : {
            ...page,
            items: [
              sample,
              {
                ...page.items[1],
                cache_status: '-',
                cache_reason: 'shared_cache_not_declared',
              },
            ],
          },
    );
  const read = vi.spyOn(AccessLogService, 'inspectDetail').mockResolvedValue({
    query: 'token=raw-secret&id=1',
    headers: [
      { name: 'accept', value: 'application/json' },
      { name: 'cookie', value: 'sid=raw-cookie' },
      { name: 'accept', value: null },
    ],
    headers_truncated: true,
    body_state: 'projected',
    body: '{"page":3,"password":"raw"}',
    body_truncated: true,
  });
  const lookup = vi
    .spyOn(AccessLogService, 'temporal')
    .mockRejectedValueOnce(new Error('not available'));
  const client = mount();
  const first = await screen.findByRole('button', {
    name: 'GET /demo',
    expanded: false,
  });
  const firstTime = first.closest('tr')?.querySelector('time');
  expect(firstTime).toHaveTextContent('12/10');
  expect(firstTime).toHaveTextContent('15:00:00');
  expect(firstTime).not.toHaveTextContent('2026');
  expect(firstTime).toHaveAttribute('dateTime', sample.logged_at);
  expect(screen.queryByText(id)).toBeNull();
  expect(search).toHaveBeenCalledTimes(1);
  expect(search.mock.calls[0][0]).not.toHaveProperty('trend');
  first.focus();
  await user.keyboard('{Enter}');
  expect(first).toHaveAttribute('aria-expanded', 'true');
  expect(first.closest('tr')?.nextElementSibling).toContainElement(
    await screen.findByText(id),
  );
  expect(await screen.findByText(id)).toBeVisible();
  expect(screen.queryByText(t.score)).toBeNull();
  expect(search).toHaveBeenCalledTimes(1);
  await user.click(screen.getByRole('tab', { name: t.evidence }));
  expect(await screen.findByText('42.1')).toBeVisible();
  expect(screen.getByText(t.actions.pass)).toBeVisible();
  expect(screen.getByText(t.families.file.lfi)).toBeVisible();
  const eventRow = screen
    .getByText(messages.attackLogs.rules['11151'])
    .closest('summary');
  expect(eventRow).not.toBeNull();
  expect(eventRow).toHaveTextContent(
    messages.attackLogs.reasons.attack_protection,
  );
  expect(eventRow?.parentElement).not.toHaveAttribute('open');
  await user.click(eventRow!);
  expect(screen.getByText(event)).toBeVisible();
  expect(
    screen.getByText('11151 · ' + messages.attackProtection.levels.balanced),
  ).toBeVisible();
  expect(search).toHaveBeenCalledWith({ request_id: id });
  expect(lookup).not.toHaveBeenCalled();
  await user.click(
    screen.getByRole('button', { name: messages.temporal.title }),
  );
  expect(await screen.findByText(messages.temporal.failed)).toBeVisible();
  expect(lookup).toHaveBeenCalledWith(
    expect.objectContaining({
      site_route_id: '18',
      exact_host: sample.host,
      remote_addr: sample.remote_addr,
      request_id: id,
    }),
  );
  expect(read).not.toHaveBeenCalled();
  await user.click(screen.getByRole('tab', { name: t.payload }));
  expect(await screen.findByText('token=raw-secret&id=1')).toBeVisible();
  expect(screen.getAllByText('accept')).toHaveLength(2);
  expect(screen.getByText('sid=raw-cookie')).toBeVisible();
  expect(screen.getByText(t.withheld)).toBeVisible();
  expect(screen.getByText(t.truncated)).toBeVisible();
  expect(screen.getByText(t.bodyTruncated)).toBeVisible();
  expect(screen.getByRole('region', { name: t.headers })).toHaveClass(
    'max-h-72',
    'overflow-y-auto',
  );
  expect(screen.getByRole('region', { name: t.body })).toHaveClass(
    'max-h-72',
    'overflow-y-auto',
  );
  expect(read).toHaveBeenCalledWith(id);
  expect(read).toHaveBeenCalledTimes(1);
  expect(await screen.findByText('{"page":3,"password":"raw"}')).toBeVisible();
  await user.click(screen.getByTestId(`request-row-toggle-${other}`));
  expect(await screen.findByTestId('cache-reason')).toHaveTextContent(
    messages.accessLogs.cacheReason.shared_cache_not_declared,
  );
  const failure = await screen.findByTestId('request-failure');
  expect(failure).toHaveTextContent(t.failure.origin_dns);
  expect(failure).toHaveTextContent('c1:10881');
  expect(failure).toHaveTextContent(t.failure.attempts + '2');
  expect(await screen.findByText(other)).toBeVisible();
  expect(screen.queryByText('{"page":3,"password":"raw"}')).toBeNull();
  await user.click(screen.getByRole('tab', { name: t.payload }));
  expect(screen.getByText(t.disabled)).toBeVisible();
  expect(read).not.toHaveBeenCalledWith(other);
  const second = screen.getByRole('button', {
    name: 'GET /two',
    expanded: true,
  });
  second.focus();
  await user.keyboard(' ');
  expect(screen.queryByText(other)).toBeNull();
  expect(second).toHaveAttribute('aria-expanded', 'false');
  expect(second).toHaveFocus();
  await waitFor(() =>
    expect(
      client.getQueryData(['openflare', 'request-detail', id]),
    ).toBeUndefined(),
  );
});

it('resets pagination on a filtered search and never silently clears malformed input', async () => {
  const user = userEvent.setup();
  const search = vi
    .spyOn(AccessLogService, 'searchRequests')
    .mockImplementation(async (q) => ({
      ...page,
      has_more: !q?.p,
      page: q?.p ?? 0,
    }));
  mount();
  await user.click(await screen.findByText(t.loadMore));
  await waitFor(() =>
    expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ p: 1 })),
  );
  await user.click(screen.getByRole('tab', { name: t.hits }));
  await waitFor(() =>
    expect(search).toHaveBeenLastCalledWith(
      expect.objectContaining({ waf_action: 'all', p: 0 }),
    ),
  );
  const input = screen.getByLabelText(t.query);
  await user.clear(input);
  await user.type(input, 'rule_id:1 AND status_code:200{Enter}');
  await waitFor(() =>
    expect(search).toHaveBeenLastCalledWith(
      expect.objectContaining({ rule_id: 1, status_code: 200, p: 0 }),
    ),
  );
  const count = search.mock.calls.length;
  await user.clear(screen.getByLabelText(t.query));
  await user.type(screen.getByLabelText(t.query), 'rule_id:0{Enter}');
  expect(await screen.findByText(t.invalid)).toBeVisible();
  expect(search).toHaveBeenCalledTimes(count);
});

it('keeps protected data hidden on expiry and retries only on an explicit action', async () => {
  const user = userEvent.setup();
  vi.spyOn(AccessLogService, 'searchRequests').mockResolvedValue(page);
  const read = vi
    .spyOn(AccessLogService, 'inspectDetail')
    .mockRejectedValueOnce(
      Object.assign(new Error('ignored'), { statusCode: 410 }),
    )
    .mockRejectedValueOnce(
      Object.assign(new Error('ignored'), { statusCode: 404 }),
    );
  mount();
  await user.click(await screen.findByRole('button', { name: 'GET /demo' }));
  await user.click(await screen.findByRole('tab', { name: t.payload }));
  expect(await screen.findByText(t.expired)).toBeVisible();
  expect(read).toHaveBeenCalledTimes(1);
  await user.click(
    screen.getByText(getRuntimeTranslator('zh-CN')('retry_b8784c8d')),
  );
  expect(await screen.findByText(t.missing)).toBeVisible();
  expect(read).toHaveBeenCalledTimes(2);
});

it('loads 50 at a time at the table end, retains rows on error, and de-duplicates late overlapping pages', async () => {
  let intersect!: () => void;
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
  const search = vi
    .spyOn(AccessLogService, 'searchRequests')
    .mockResolvedValueOnce(page)
    .mockRejectedValueOnce(new Error('partial'))
    .mockResolvedValueOnce({
      ...page,
      page: 1,
      has_more: false,
      items: [
        sample,
        { ...sample, id: '3', request_id: 'a'.repeat(32), path: '/more' },
      ],
    });
  mount();
  await screen.findByRole('button', { name: 'GET /demo' });
  expect(root).toBe(screen.getByRole('region', { name: t.title }));
  expect(screen.getByRole('columnheader', { name: t.domain })).toBeVisible();
  expect(screen.getByRole('columnheader', { name: t.country })).toBeVisible();
  expect(screen.getByRole('columnheader', { name: t.cache })).toBeVisible();
  expect(screen.getByText(messages.accessLogs.cache.hit)).toBeVisible();
  expect(screen.getByText(messages.accessLogs.cache.origin)).toBeVisible();
  expect(screen.queryByText(t.loadMore)).toBeNull();
  act(() => {
    intersect();
    intersect();
  });
  expect(await screen.findByText(t.loadFailed)).toBeVisible();
  expect(screen.getByRole('button', { name: 'GET /demo' })).toBeVisible();
  await user.click(
    screen.getByText(getRuntimeTranslator('zh-CN')('retry_b8784c8d')),
  );
  expect(
    await screen.findByRole('button', { name: 'GET /more' }),
  ).toBeVisible();
  expect(screen.getAllByRole('button', { name: 'GET /demo' })).toHaveLength(1);
  const first = search.mock.calls[0][0];
  expect(
    search.mock.calls.map(([q]) => [q?.p, q?.page_size, q?.since, q?.until]),
  ).toEqual([0, 1, 1].map((n) => [n, 50, first?.since, first?.until]));
});

it('selects existing edge nodes and detection rules from searchable choices', async () => {
  const user = userEvent.setup();
  const search = vi
    .spyOn(AccessLogService, 'searchRequests')
    .mockResolvedValue(page);
  vi.spyOn(NodeService, 'listNodes').mockResolvedValue([
    {
      node_id: 'edge-a',
      node_type: 'edge_node',
      name: '边缘 A',
      ip: '192.0.2.10',
    },
    {
      node_id: 'compute-1',
      node_type: 'compute_node',
      name: '计算 1',
      ip: '192.0.2.11',
    },
  ] as NodeItem[]);
  mount();
  await screen.findByTestId(`request-row-toggle-${id}`);

  await user.click(screen.getByTestId('request-facet-node_id'));
  expect(
    await screen.findByTestId('request-facet-option-node_id-edge-a'),
  ).toBeVisible();
  expect(
    screen.queryByTestId('request-facet-option-node_id-compute-1'),
  ).toBeNull();
  expect(screen.getByTestId('request-facet-search-node_id')).toBeVisible();
  await user.click(screen.getByTestId('request-facet-option-node_id-edge-a'));
  await waitFor(() =>
    expect(search).toHaveBeenLastCalledWith(
      expect.objectContaining({ node_id: 'edge-a' }),
    ),
  );

  await user.click(screen.getByTestId('request-facet-rule_id'));
  const ruleSearch = await screen.findByTestId('request-facet-search-rule_id');
  await user.type(ruleSearch, '11151');
  const ruleOption = await screen.findByTestId(
    'request-facet-option-rule_id-11151',
  );
  expect(ruleOption).toHaveTextContent(messages.attackLogs.rules['11151']);
  expect(
    screen.queryByTestId('request-facet-option-rule_id-920100'),
  ).toBeNull();
  await user.click(ruleOption);
  await waitFor(() =>
    expect(search).toHaveBeenLastCalledWith(
      expect.objectContaining({ node_id: 'edge-a', rule_id: 11151 }),
    ),
  );
});

it('toggles base64 binary body preview without altering raw payload', async () => {
  const user = userEvent.setup();
  vi.spyOn(AccessLogService, 'searchRequests').mockResolvedValue(page);
  const raw = btoa('hello\x00world');
  vi.spyOn(AccessLogService, 'inspectDetail').mockResolvedValue({
    headers: [{ name: 'content-encoding', value: 'gzip' }],
    headers_truncated: false,
    body_state: 'projected',
    body: raw,
    body_encoding: 'base64',
  });
  mount();
  await user.click(await screen.findByRole('button', { name: 'GET /demo' }));
  await user.click(await screen.findByRole('tab', { name: t.payload }));
  expect(await screen.findByText(raw)).toBeVisible();
  await user.click(screen.getByRole('button', { name: t.decodedText }));
  expect(await screen.findByText(/hello/)).toBeVisible();
  await user.click(screen.getByRole('button', { name: t.rawBase64 }));
  expect(await screen.findByText(raw)).toBeVisible();
});

it('displays resolved WAF flow, node and attack group names alongside raw identifiers', async () => {
  const user = userEvent.setup();
  const namedEvent = '4'.repeat(32);
  const typedEvent = '5'.repeat(32);
  vi.spyOn(AccessLogService, 'searchRequests').mockImplementation(async (q) =>
    q?.request_id
      ? {
          ...page,
          items: [
            {
              ...sample,
              detections: [
                {
                  event_id: namedEvent,
                  ordinal: 0,
                  flow_id: '4',
                  flow_name: '全局防护',
                  flow_node_id: 'ip_match-0da6de67',
                  flow_node_name: '黑名单',
                  flow_node_type: 'ip_match',
                  reason: 'ip_match',
                },
                {
                  event_id: typedEvent,
                  ordinal: 1,
                  flow_id: '4',
                  flow_name: '全局防护',
                  flow_node_id: 'security_check-12345678',
                  flow_node_type: 'security_check',
                  attack_group_id: '12',
                  attack_group_name: '严格模式',
                  reason: 'attack_protection',
                  rule_id: 11151,
                  rule_level: 'balanced',
                },
              ],
            },
          ],
        }
      : page,
  );
  mount();
  await user.click(await screen.findByTestId(`request-row-toggle-${id}`));
  await user.click(screen.getByTestId('request-inspector-tab-evidence'));

  const namedItem = await screen.findByTestId(`detection-item-${namedEvent}`);
  expect(
    within(namedItem).getByText(`${t.event.replace('{number}', '1')} · 黑名单`),
  ).toBeVisible();
  await user.click(screen.getByTestId(`detection-summary-${namedEvent}`));
  expect(within(namedItem).getByText('(4 / ip_match-0da6de67)')).toBeVisible();
  expect(
    within(namedItem).getByTestId(`detection-flow-link-${namedEvent}`),
  ).toHaveAttribute('href', '/waf/rules/editor?id=4');

  const typedItem = screen.getByTestId(`detection-item-${typedEvent}`);
  await user.click(screen.getByTestId(`detection-summary-${typedEvent}`));
  expect(
    within(typedItem).getByText('(4 / security_check-12345678)'),
  ).toBeVisible();
  expect(
    within(typedItem).getByTestId(`detection-flow-${typedEvent}`),
  ).toHaveTextContent(
    `全局防护 / ${getRuntimeTranslator('zh-CN')('security_checks_e09822e6')}`,
  );
  expect(within(typedItem).getByText('严格模式')).toBeVisible();
  expect(within(typedItem).getByText('(12)')).toBeVisible();
});

it('selects status_class from the sidebar facet and clears exact status_code', async () => {
  const user = userEvent.setup();
  const search = vi
    .spyOn(AccessLogService, 'searchRequests')
    .mockResolvedValue(page);
  mount('status_code=502');
  await screen.findByTestId(`request-row-toggle-${id}`);
  expect(search).toHaveBeenLastCalledWith(
    expect.objectContaining({ status_code: 502 }),
  );

  await user.click(screen.getByTestId('request-facet-status_class'));
  await user.click(screen.getByTestId('request-facet-choice-status_class-5xx'));
  await waitFor(() => {
    expect(search).toHaveBeenLastCalledWith(
      expect.objectContaining({ status_class: '5xx' }),
    );
  });
  expect(search.mock.lastCall?.[0]).not.toHaveProperty('status_code');
});
