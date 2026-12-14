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
import { NextIntlClientProvider, createTranslator } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';
import { splitMembers } from '@/app/(main)/ip-groups/editor/members';
import IPGroupEditor from '@/app/(main)/ip-groups/editor/page';
import IPGroupsPage from '@/app/(main)/ip-groups/page';
import IPGroupDetail from '@/app/(main)/ip-groups/detail/page';
import { TooltipProvider } from '@/components/ui/tooltip';
import { WafService, type WAFIPGroup } from '@/lib/services/openflare';
import { formatIPGroupBanRemaining } from '@/lib/utils/ip-group';
import messages from '@/messages/zh-CN.json';

const route = vi.hoisted(() => ({
  admin: true,
  demo: false,
  search: 'id=3',
  replace: vi.fn(),
  push: vi.fn(),
}));
vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams(route.search),
  useRouter: () => ({ replace: route.replace, push: route.push }),
}));
vi.mock('@/contexts/user-context', () => ({
  useUser: () => ({ user: { is_admin: route.admin }, loading: false }),
}));
vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => ({
    config: { demo_mode: String(route.demo) },
    loading: false,
  }),
}));

const t = createTranslator({
  locale: 'zh-CN',
  messages,
  namespace: 'ipGroups',
});
const group: WAFIPGroup = {
  id: 3,
  name: 'Office',
  type: 'manual',
  enabled: true,
  ip_list: ['192.0.2.0/24', '2001:db8::1'],
  auto_config: {},
  subscription_url: '',
  subscription_format: 'text',
  subscription_mapping_rule: '',
  sync_interval_minutes: 1440,
  last_sync_status: '',
  last_sync_message: '',
  referenced_by_rule_count: 0,
  created_at: '2026-12-12T08:36:11Z',
  updated_at: '2026-12-12T08:36:11Z',
};
const risk: WAFIPGroup = {
  ...group,
  id: 2,
  name: 'High-risk IP',
  type: 'automatic',
  builtin_key: 'high_risk',
  ip_list: [],
  sync_interval_minutes: 5,
  auto_config: { score_threshold: 70 },
};
const feed: WAFIPGroup = {
  ...group,
  id: 9,
  name: 'Cloudflare WARP ingress',
  type: 'subscription',
  builtin_key: 'cloudflare_warp',
  subscription_url: 'https://developers.cloudflare.com/',
  enabled: false,
};
function mount(page: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <MotionConfig reducedMotion='always'>
        <TooltipProvider>
          <QueryClientProvider client={client}>{page}</QueryClientProvider>
        </TooltipProvider>
      </MotionConfig>
    </NextIntlClientProvider>,
  );
}
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  route.admin = true;
  route.demo = false;
  route.search = 'id=3';
  route.replace.mockReset();
  route.push.mockReset();
});

it('previews the risk group first and filters the selection by address without changing names', async () => {
  const user = userEvent.setup();
  vi.spyOn(WafService, 'listIPGroups').mockResolvedValue([group, risk, feed]);
  const save = vi.spyOn(WafService, 'updateIPGroup').mockResolvedValue(risk);
  mount(<IPGroupsPage />);
  const input = await screen.findByRole('spinbutton', {
    name: t('intel.threshold'),
  });
  const interval = screen.getByRole('spinbutton', {
    name: t('dialog.syncInterval'),
  });
  expect(input).toHaveValue(70);
  expect(interval).toHaveValue(5);
  expect(screen.getByText(t('intel.pendingMembers'))).toBeInTheDocument();
  await user.clear(input);
  await user.type(input, '0');
  await user.click(screen.getByRole('button', { name: messages.common.save }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      2,
      expect.objectContaining({
        ip_list: [],
        auto_config: { score_threshold: 0 },
        sync_interval_minutes: 5,
      }),
    ),
  );
  await user.click(screen.getByRole('radio', { name: feed.name }));
  expect(screen.getByText(t('intel.warp'))).toBeInTheDocument();
  await user.click(
    screen.getByRole('switch', {
      name: t('intel.toggle', { name: feed.name }),
    }),
  );
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      9,
      expect.objectContaining({ enabled: true, ip_list: [] }),
    ),
  );
  const filter = screen.getByRole('textbox', { name: t('intel.search') });
  await user.type(filter, 'Office');
  expect(screen.getByRole('radio', { name: group.name })).toBeChecked();
  expect(screen.getByRole('link', { name: '192.0.2.0/24' })).toHaveAttribute(
    'href',
    '/ip-profiles?remote_addr=192.0.2.0%2F24',
  );
  expect(screen.getByRole('link', { name: t('actions.view') })).toHaveAttribute(
    'href',
    '/ip-groups/detail?id=3',
  );
  await user.clear(filter);
  await user.type(filter, '192.0.2');
  expect(
    screen.queryByRole('radio', { name: risk.name }),
  ).not.toBeInTheDocument();
  await user.type(filter, '99');
  expect(screen.getByText(t('intel.noMatch'))).toBeInTheDocument();
});

it('serializes the group switch and threshold write from a shared snapshot', async () => {
  const user = userEvent.setup();
  const pending = Promise.withResolvers<WAFIPGroup>();
  vi.spyOn(WafService, 'listIPGroups').mockResolvedValue([risk]);
  const update = vi
    .spyOn(WafService, 'updateIPGroup')
    .mockReturnValue(pending.promise);
  mount(<IPGroupsPage />);
  const toggle = await screen.findByRole('switch');
  const save = screen.getByRole('button', { name: messages.common.save });
  await user.click(toggle);
  await waitFor(() => expect(toggle).toBeDisabled());
  expect(save).toBeDisabled();
  await user.click(save);
  expect(update).toHaveBeenCalledTimes(1);
  pending.resolve(risk);
  await waitFor(() => expect(save).toBeEnabled());
});

it('offers a return link for a missing id without requesting a group', () => {
  route.search = '';
  const get = vi.spyOn(WafService, 'getIPGroup');
  mount(<IPGroupDetail />);
  expect(get).not.toHaveBeenCalled();
  expect(screen.getByRole('alert')).toHaveTextContent(t('viewDialog.noGroup'));
  expect(screen.getByRole('link', { name: t('intel.back') })).toHaveAttribute(
    'href',
    '/ip-groups',
  );
});

it('retries a failed group read and shows an empty member list', async () => {
  const user = userEvent.setup();
  const get = vi
    .spyOn(WafService, 'getIPGroup')
    .mockRejectedValueOnce(new Error('temporarily unavailable'))
    .mockResolvedValueOnce({ ...group, ip_list: [] });
  mount(<IPGroupDetail />);
  expect(screen.getByText(t('loading'))).toBeInTheDocument();
  await user.click(
    await screen.findByRole('button', {
      name: messages.runtime.retry_b8784c8d,
    }),
  );
  expect(await screen.findByText(t('viewDialog.empty'))).toBeInTheDocument();
  expect(get).toHaveBeenCalledTimes(2);
});

it('removes only the explicitly selected displayed members in one confirmed update', async () => {
  const user = userEvent.setup();
  const ips = Array.from({ length: 52 }, (_, i) => '192.0.2.' + (i + 1));
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...group,
    ip_list: ips,
  });
  const save = vi.spyOn(WafService, 'updateIPGroup').mockResolvedValue(group);
  mount(<IPGroupDetail />);
  await user.click(
    await screen.findByRole('checkbox', { name: t('intel.selectLoaded') }),
  );
  await user.click(
    screen.getByRole('button', {
      name: t('intel.removeSelected', { count: 50 }),
    }),
  );
  expect(save).not.toHaveBeenCalled();
  await user.click(
    screen.getByRole('button', { name: messages.common.delete }),
  );
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      3,
      expect.objectContaining({ ip_list: ips.slice(50) }),
    ),
  );
  expect(save).toHaveBeenCalledTimes(1);
});
it('orders all members before rendering a batch and filters by local country', async () => {
  HTMLElement.prototype.scrollIntoView ??= vi.fn();
  HTMLElement.prototype.hasPointerCapture ??= vi.fn(() => false);
  const user = userEvent.setup();
  const ips = Array.from({ length: 56 }, (_, i) => '192.0.2.' + (i + 1));
  const get = vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...group,
    type: 'automatic',
    ip_list: ips,
    auto_config: { ttl: 3600 },
    ext_ips: ips.slice(0, -1).map((ip, i) => ({
      ip,
      captured_at: new Date(Date.UTC(2026, 10, 1, 0, i)).toISOString(),
    })),
    member_countries: Object.fromEntries(
      ips.slice(0, -1).map((ip, i) => [ip, i === 54 ? 'CA' : 'US']),
    ),
  });
  mount(<IPGroupDetail />);
  const sort = await screen.findByRole('button', {
    name: t('viewDialog.capturedAt'),
  });
  expect(get).toHaveBeenCalledWith(3, true);
  await user.click(sort);
  const table = screen.getByRole('table');
  const first = () => within(table).getAllByRole('link')[0];
  expect(first()).toHaveTextContent(ips[54]);
  expect(sort.closest('th')).toHaveAttribute('aria-sort', 'descending');
  await user.click(sort);
  expect(first()).toHaveTextContent(ips[0]);
  await user.click(screen.getByRole('button', { name: t('intel.remaining') }));
  expect(first()).toHaveTextContent(ips[54]);
  const filter = screen.getByRole('combobox', { name: t('intel.country') });
  await user.click(filter);
  await user.click(
    screen.getByRole('option', {
      name: new Intl.DisplayNames(['zh-CN'], { type: 'region' }).of('CA'),
    }),
  );
  expect(within(table).getAllByRole('link')).toHaveLength(1);
  expect(first()).toHaveTextContent(ips[54]);
  await user.click(filter);
  await user.click(
    screen.getByRole('option', { name: t('intel.unknownCountry') }),
  );
  expect(first()).toHaveTextContent(ips[55]);
  expect(within(table).getAllByRole('link')).toHaveLength(1);
});

it('keeps provider members read-only and exposes the last failure and previous ranges', async () => {
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...feed,
    id: 3,
    enabled: true,
    last_sync_status: 'failed',
    last_sync_message: 'temporarily unavailable',
  });
  mount(<IPGroupDetail />);
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'temporarily unavailable',
  );
  expect(screen.getByRole('link', { name: '2001:db8::1' })).toHaveAttribute(
    'href',
    '/ip-profiles?remote_addr=2001%3Adb8%3A%3A1',
  );
  expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: t('actions.delete') }),
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: t('actions.syncNow') }),
  ).toBeEnabled();
});
it('shows actual score, confidence and assessment without exposing Expr actions for the risk group', async () => {
  const user = userEvent.setup();
  const syncedRisk: WAFIPGroup = {
    ...risk,
    id: 3,
    ip_list: ['192.0.2.4'],
    ext_ips: [
      {
        ip: '192.0.2.4',
        score: 79,
        confidence: 0.85,
        captured_at: group.created_at,
      },
    ],
  };
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue(syncedRisk);
  const sync = vi.spyOn(WafService, 'syncIPGroup').mockResolvedValue({
    group: syncedRisk,
    ip_count: 1,
    synced_at: group.created_at,
    next_sync_at: group.created_at,
    status: 'success',
    message: 'ok',
  });
  mount(<IPGroupDetail />);
  expect(await screen.findByText('79')).toBeInTheDocument();
  expect(screen.getByText('85%')).toBeInTheDocument();
  const syncBtn = screen.getByRole('button', { name: t('actions.syncNow') });
  expect(syncBtn).toBeEnabled();
  await user.click(syncBtn);
  await waitFor(() => expect(sync).toHaveBeenCalledWith(3));
  expect(
    screen.queryByRole('button', { name: t('actions.runNow') }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: t('actions.test') }),
  ).not.toBeInTheDocument();
});
it('runs an existing Expr test with its original config and no save', async () => {
  const user = userEvent.setup();
  const auto_config = {
    lookback: '10m',
    ttl: 3600,
    rules: [{ name: 'Traffic', expr: 'request_count > 100' }],
  };
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...group,
    type: 'automatic',
    auto_config,
  });
  const test = vi.spyOn(WafService, 'testIPGroup').mockResolvedValue({
    lookback: '10m',
    rule_count: 1,
    matched_ips: [],
    matched_count: 0,
    tested_at: group.created_at,
  });
  const save = vi.spyOn(WafService, 'updateIPGroup');
  mount(<IPGroupDetail />);
  await user.click(
    await screen.findByRole('button', { name: t('actions.test') }),
  );
  expect(await screen.findByText(t('testDialog.noMatch'))).toBeInTheDocument();
  expect(test).toHaveBeenCalledWith({ auto_config });
  expect(save).not.toHaveBeenCalled();
});
it.each(['admin', 'demo'])(
  'guards group reads in %s-restricted sessions',
  async (mode) => {
    route.admin = mode !== 'admin';
    route.demo = mode === 'demo';
    const list = vi.spyOn(WafService, 'listIPGroups');
    const detail = vi.spyOn(WafService, 'getIPGroup');
    mount(
      <>
        <IPGroupsPage />
        <IPGroupDetail />
        <IPGroupEditor />
        <IPGroupEditor />
      </>,
    );
    expect(list).not.toHaveBeenCalled();
    expect(detail).not.toHaveBeenCalled();
  },
);

it('shows the custom feed origin without exposing subscription details in the preview', async () => {
  vi.spyOn(WafService, 'listIPGroups').mockResolvedValue([
    {
      ...group,
      type: 'subscription',
      subscription_url: 'https://example.test/private/list?key=sample',
    },
  ]);
  mount(<IPGroupsPage />);
  expect(await screen.findByText('https://example.test')).toBeInTheDocument();
  expect(screen.queryByText(/private\/list/)).not.toBeInTheDocument();
});

it('creates one manual group with unique pasted entries and counts overlapping IPv4 ranges once', async () => {
  route.search = '';
  const user = userEvent.setup();
  const save = vi.spyOn(WafService, 'createIPGroup').mockResolvedValue(group);
  const read = vi.spyOn(WafService, 'getIPGroup');
  mount(<IPGroupEditor />);
  expect(read).not.toHaveBeenCalled();
  expect(screen.getByRole('link', { name: t('intel.back') })).toHaveAttribute(
    'href',
    '/ip-groups',
  );
  await user.type(
    screen.getByRole('textbox', { name: t('dialog.name') }),
    'Office',
  );
  await user.click(screen.getByRole('switch', { name: t('dialog.enable') }));
  const input = screen.getByRole('textbox', { name: t('dialog.ipList') });
  await user.click(input);
  await user.paste(
    '192.0.2.0/24\n192.0.2.1\n192.0.2.1\n2001:db8::1\n192.0.2.1/33',
  );
  expect(screen.getByRole('alert')).toHaveTextContent('192.0.2.1/33');
  expect(screen.getByRole('button', { name: t('create') })).toBeDisabled();
  const bulk = screen.getByRole('textbox', { name: t('intel.paste') });
  await user.clear(bulk);
  await user.paste('192.0.2.0/24\n192.0.2.1\n192.0.2.1\n2001:db8::1');
  await user.click(screen.getByRole('button', { name: t('intel.add') }));
  expect(
    screen.getByText(t('intel.ipCounts', { v4: '256', v6: '1' })),
  ).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: t('create') }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Office',
        type: 'manual',
        enabled: false,
        ip_list: ['192.0.2.0/24', '192.0.2.1', '2001:db8::1'],
      }),
    ),
  );
  await waitFor(() =>
    expect(route.replace).toHaveBeenCalledWith('/ip-groups/detail?id=3'),
  );
});

it('posts only fields of the selected custom subscription', async () => {
  route.search = '';
  const user = userEvent.setup();
  const save = vi.spyOn(WafService, 'createIPGroup').mockResolvedValue(group);
  mount(<IPGroupEditor />);
  await user.type(
    screen.getByRole('textbox', { name: t('dialog.name') }),
    'Feeds',
  );
  await user.type(
    screen.getByRole('textbox', { name: t('dialog.ipList') }),
    '192.0.2.1',
  );
  await user.click(
    screen.getByRole('radio', { name: t('types.subscription') }),
  );
  await user.type(
    screen.getByRole('textbox', { name: t('dialog.subscriptionUrl') }),
    'https://example.test/list',
  );
  const interval = screen.getByRole('spinbutton');
  await user.clear(interval);
  await user.type(interval, '60');
  await user.click(screen.getByRole('radio', { name: t('types.manual') }));
  await user.click(
    screen.getByRole('radio', { name: t('types.subscription') }),
  );
  expect(
    screen.getByRole('textbox', { name: t('dialog.subscriptionUrl') }),
  ).toHaveValue('https://example.test/list');
  await user.click(screen.getByRole('button', { name: t('create') }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({
        sync_interval_minutes: 60,
        name: 'Feeds',
        type: 'subscription',
        subscription_url: 'https://example.test/list',
        ip_list: [],
        auto_config: {},
      }),
    ),
  );
});

it('previews the draft Expr preset once without writing or adding it twice', async () => {
  route.search = '';
  const user = userEvent.setup();
  const save = vi.spyOn(WafService, 'createIPGroup');
  const test = vi.spyOn(WafService, 'testIPGroup').mockResolvedValue({
    lookback: '1h',
    rule_count: 1,
    matched_ips: [],
    matched_count: 0,
    tested_at: group.created_at,
  });
  mount(<IPGroupEditor />);
  await user.click(screen.getByRole('radio', { name: t('types.automatic') }));
  const preset = screen.getByRole('button', { name: t('presets.scan404') });
  await user.click(preset);
  await user.click(preset);
  await user.click(screen.getByRole('button', { name: t('actions.test') }));
  expect(await screen.findByText(t('testDialog.noMatch'))).toBeInTheDocument();
  expect(test).toHaveBeenCalledWith({
    auto_config: {
      lookback: '1h',
      ttl: -1,
      rules: [
        {
          name: expect.any(String),
          expr: 'request_count > 100 && StatusRatio(404) >= 0.8',
        },
      ],
    },
  });
  expect(save).not.toHaveBeenCalled();
}, 12_000);

it('protects built-in groups even when the editor is opened by URL', async () => {
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({ ...risk, id: 3 });
  mount(<IPGroupEditor />);
  expect(await screen.findByText(t('intel.readOnly'))).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: t('dialog.save') }),
  ).not.toBeInTheDocument();
});

it('keeps existing group members and returns to the edited detail', async () => {
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue(group);
  const save = vi.spyOn(WafService, 'updateIPGroup').mockResolvedValue(group);
  const user = userEvent.setup();
  mount(<IPGroupEditor />);
  await user.type(
    await screen.findByRole('textbox', { name: t('dialog.name') }),
    ' West',
  );
  await user.click(screen.getByRole('button', { name: t('dialog.save') }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      group.id,
      expect.objectContaining({ name: 'Office West', ip_list: group.ip_list }),
    ),
  );
  expect(route.replace).toHaveBeenCalledWith('/ip-groups/detail?id=3');
});

it('opens the editor from a custom group and preserves members when switching to a manual list', async () => {
  const user = userEvent.setup();
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...group,
    type: 'subscription',
    subscription_url: 'https://example.test/list',
  });
  const save = vi.spyOn(WafService, 'updateIPGroup').mockResolvedValue(group);
  const detail = mount(<IPGroupDetail />);
  await user.click(
    await screen.findByRole('button', { name: t('actions.edit') }),
  );
  expect(route.push).toHaveBeenCalledWith('/ip-groups/editor?id=3');
  detail.unmount();
  mount(<IPGroupEditor />);
  await user.click(
    await screen.findByRole('radio', { name: t('types.manual') }),
  );
  await user.type(
    screen.getByRole('textbox', { name: t('viewDialog.searchPlaceholder') }),
    '2001{Enter}',
  );
  expect(save).not.toHaveBeenCalled();
  await user.click(screen.getByRole('button', { name: t('dialog.save') }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      group.id,
      expect.objectContaining({
        type: 'manual',
        ip_list: group.ip_list,
        subscription_url: '',
      }),
    ),
  );
});

it('deduplicates masked networks and equivalent address forms before counting members', () => {
  const result = splitMembers(
    '192.0.2.1/25 192.0.2.64/25 192.0.2.1 2001:0DB8::2/64 2001:db8::/64 2001:db8::0001 2001:DB8::1 ::ffff:192.0.2.10 ::ffff:c000:20a',
  );
  expect(result.invalid).toEqual([]);
  expect(result.rows).toEqual([
    '192.0.2.0/25',
    '192.0.2.1',
    '2001:db8::/64',
    '2001:db8::1',
    '::ffff:192.0.2.10',
  ]);
});

it('does not publish the previous draft preview or rewrite unrelated Expr fields when adding a preset', async () => {
  const user = userEvent.setup();
  vi.spyOn(WafService, 'getIPGroup').mockResolvedValue({
    ...group,
    type: 'automatic',
    auto_config: { lookback_minutes: '15', ttl: 120, rules: [] },
  });
  const pending =
    Promise.withResolvers<Awaited<ReturnType<typeof WafService.testIPGroup>>>();
  vi.spyOn(WafService, 'testIPGroup').mockReturnValue(pending.promise);
  const save = vi.spyOn(WafService, 'updateIPGroup').mockResolvedValue(group);
  mount(<IPGroupEditor />);
  await user.click(
    await screen.findByRole('button', { name: t('actions.test') }),
  );
  await user.click(screen.getByRole('button', { name: t('presets.scan404') }));
  await act(async () => {
    pending.resolve({
      matched_count: 0,
      matched_ips: [],
      lookback: '15m',
      rule_count: 0,
      tested_at: group.created_at,
    });
    await pending.promise;
  });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: t('dialog.save') }));
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      group.id,
      expect.objectContaining({
        ip_list: group.ip_list,
        auto_config: {
          lookback_minutes: '15',
          ttl: 120,
          rules: [expect.objectContaining({ expr: expect.any(String) })],
        },
      }),
    ),
  );
});

it('switches the editor sidebar card to the Expr syntax guide only in automatic mode', async () => {
  route.search = '';
  const user = userEvent.setup();
  mount(<IPGroupEditor />);
  expect(screen.getByText(t('intel.referenceTitle'))).toBeInTheDocument();
  expect(screen.queryByText(t('syntax.title'))).not.toBeInTheDocument();

  await user.click(screen.getByRole('radio', { name: t('types.automatic') }));
  expect(screen.getByText(t('syntax.title'))).toBeInTheDocument();
  expect(screen.queryByText(t('intel.referenceTitle'))).not.toBeInTheDocument();
  for (const token of [
    'lookback',
    'ttl',
    'rules[].expr',
    'request_count',
    'last_seen_unix',
    'StatusCount(code)',
    'StatusRatio(code)',
  ]) {
    expect(screen.getByText(token)).toBeInTheDocument();
  }

  await user.click(screen.getByRole('radio', { name: t('types.manual') }));
  expect(screen.getByText(t('intel.referenceTitle'))).toBeInTheDocument();
  expect(screen.queryByText(t('syntax.title'))).not.toBeInTheDocument();
});

it('formats sub-minute unexpired TTL remaining time as at least 1 minute', () => {
  const capturedAt = '2026-12-14T00:00:00.000Z';
  const translate = (
    key:
      | 'ban.permanent'
      | 'ban.expired'
      | 'ban.minutesLater'
      | 'ban.hoursLater',
    values?: { count: number },
  ) => t(key, values);
  expect(
    formatIPGroupBanRemaining(
      capturedAt,
      60,
      new Date('2026-12-14T00:00:50.000Z'),
      translate,
    ),
  ).toBe(t('ban.minutesLater', { count: 1 }));
  expect(
    formatIPGroupBanRemaining(
      capturedAt,
      60,
      new Date('2026-12-14T00:01:00.000Z'),
      translate,
    ),
  ).toBe(t('ban.expired'));
});
