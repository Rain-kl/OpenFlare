import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MotionConfig } from 'motion/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';
import {
  IncidentDashboard,
  incidentLink,
} from '@/app/(main)/attack-logs/components/incident-dashboard';
import {
  initialRequestSearch,
  requestQuery,
  parseSearch,
} from '@/app/(main)/access-logs/components/request-filters';
import {
  AccessLogService,
  type SecurityIncident,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';
import { TooltipProvider } from '@/components/ui/tooltip';
import { requestMicros } from '@/lib/utils/request-time';

const t = messages.incidents;
const row: SecurityIncident = {
  site_route_id: '9223372036854775807',
  host: 'example.test',
  remote_addr: '2001:db8::1',
  region: '',
  first: '2026-12-10T09:01:01.300001Z',
  last: '2026-12-10T09:01:01.300001Z',
  until: '2026-12-10T09:01:01.300002Z',
  ongoing: true,
  requests: 1,
  blocked: 0,
  detection_count: 2,
  detections_truncated: true,
};
const common = {
  as_of: '2026-12-10T09:01:02Z',
  gap_seconds: 300,
  page: 0,
  page_size: 30,
  has_more: false,
};
function mount() {
  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <MotionConfig reducedMotion='always'>
        <QueryClientProvider client={new QueryClient()}>
          <TooltipProvider>
            <IncidentDashboard onHistory={vi.fn()} />
          </TooltipProvider>
        </QueryClientProvider>
      </MotionConfig>
    </NextIntlClientProvider>,
  );
}
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});
it('drills down to exactly one microsecond, a full-width route ID and the same host and IP', () => {
  for (const site_route_id of [row.site_route_id, '0']) {
    const query = incidentLink({ ...row, site_route_id }).split('?')[1];
    const state = initialRequestSearch(query);
    expect(state.valid).toBe(true);
    expect(requestQuery(state.clauses, state.window, 0)).toMatchObject({
      site_route_id,
      exact_host: row.host,
      remote_addr: row.remote_addr,
      since: row.first,
      until: row.until,
      waf_action: 'all',
    });
  }
  expect(
    requestMicros('2026-12-10T09:06:01.3Z') - requestMicros(row.first),
  ).toBe(299999999);
  expect(initialRequestSearch('site_route_id=9223372036854775808').valid).toBe(
    false,
  );
  expect(parseSearch('exact_host:example.test AND host:example')).toBeNull();
});
it('uses backend states and preserves a fixed time window when paging', async () => {
  const user = userEvent.setup();
  vi.spyOn(AccessLogService, 'sitePosture').mockResolvedValue({
    ...common,
    sites: 1,
    active_sites: 0,
    quiet_sites: 1,
    ongoing: 0,
    blocked: 0,
    outside_roster: 2,
    items: [
      {
        site_route_id: '12',
        name: 'quiet.example',
        requests: 0,
        ongoing: 0,
        blocked: 0,
      },
    ],
  });
  const get = vi.spyOn(AccessLogService, 'incidents').mockResolvedValue({
    ...common,
    items: [row],
    since: '2026-12-10T08:01:02Z',
    until: common.as_of,
    has_more: true,
  });
  const hit = {
    evidence_id: 'd'.repeat(64),
    scenario: 'openflare/repeated-429',
    scenario_version: '1.0',
    host: row.host,
    site_route_id: row.site_route_id,
    start: row.first,
    end: row.last,
    available_at: common.as_of,
    event_count: 11,
    request_ids: ['a'.repeat(32), 'b'.repeat(32)],
  };
  const window = { since: '2026-12-10T08:01:02Z', until: common.as_of };
  const evidence = vi
    .spyOn(AccessLogService, 'temporal')
    .mockResolvedValueOnce({ ...window, items: [hit], has_more: true })
    .mockResolvedValueOnce({ ...window, items: [], has_more: false });
  mount();
  expect(await screen.findByText(t.noRecent)).toBeVisible();
  expect(await screen.findByText(t.ongoing)).toBeVisible();
  const hrefs = screen.getAllByRole('link').map((x) => x.getAttribute('href'));
  expect(hrefs).toContain(incidentLink(row));
  expect(hrefs).toContain(
    '/ip-profiles?' +
      new URLSearchParams({
        remote_addr: row.remote_addr,
        until: row.until,
      }).toString(),
  );
  expect(screen.getByText('0 / 1', { selector: 'td' })).toBeVisible();
  expect(evidence).not.toHaveBeenCalled();
  const inspect = screen.getByRole('button', {
    name: messages.temporal.inspect
      .replace('{ip}', row.remote_addr)
      .replace('{host}', row.host),
  });
  await user.click(inspect);
  expect(await screen.findByText(messages.temporal.rate)).toBeVisible();
  const scope = {
    ...window,
    remote_addr: row.remote_addr,
    site_route_id: row.site_route_id,
    exact_host: row.host,
  };
  expect(evidence).toHaveBeenCalledWith(scope);
  await user.click(
    screen.getByText(messages.temporal.links.replace('{n}', '2')),
  );
  const linked = screen.getByText(hit.request_ids[0]).getAttribute('href')!;
  expect(initialRequestSearch(linked.split('?')[1]).clauses.request_id).toEqual(
    hit.request_ids[0],
  );
  await user.click(screen.getByText(messages.temporal.more));
  await waitFor(() =>
    expect(evidence).toHaveBeenLastCalledWith({
      ...scope,
      before: hit.end,
      before_id: hit.evidence_id,
    }),
  );
  expect(screen.getByText('0 / 1', { selector: 'td' })).toBeVisible();
  await user.click(inspect);
  expect(screen.queryByText(messages.temporal.rate)).toBeNull();
  await user.click(screen.getByText(messages.requestDesk.next));
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      expect.objectContaining({ p: 1, until: common.as_of }),
    ),
  );
});
it('never displays a failed inventory or log query as healthy', async () => {
  vi.spyOn(AccessLogService, 'sitePosture').mockRejectedValue(
    new Error('test'),
  );
  vi.spyOn(AccessLogService, 'incidents').mockRejectedValue(new Error('test'));
  mount();
  expect(await screen.findByText(t.sitesError)).toBeVisible();
  expect(await screen.findByText(t.eventsError)).toBeVisible();
  expect(screen.queryByText(t.noRecent)).toBeNull();
});
it('appends site pages of thirty, preserves loaded sites on error, and deduplicates a moving site', async () => {
  vi.stubGlobal('IntersectionObserver', undefined);
  try {
    const user = userEvent.setup();
    const rows = Array.from({ length: 31 }, (_, index) => ({
      site_route_id: String(index + 1),
      name: `site-${index + 1}.example.test`,
      requests: 0,
      ongoing: 0,
      blocked: 0,
    }));
    const summary = {
      ...common,
      sites: 31,
      active_sites: 0,
      quiet_sites: 31,
      ongoing: 0,
      blocked: 0,
      outside_roster: 0,
    };
    const sites = vi
      .spyOn(AccessLogService, 'sitePosture')
      .mockResolvedValueOnce({
        ...summary,
        page: 0,
        has_more: true,
        items: rows.slice(0, 30),
      })
      .mockRejectedValueOnce(new Error('temporary read failure'))
      .mockResolvedValueOnce({
        ...summary,
        page: 1,
        has_more: false,
        items: rows.slice(29),
      });
    const events = vi.spyOn(AccessLogService, 'incidents').mockResolvedValue({
      ...common,
      items: [],
      since: common.as_of,
      until: common.as_of,
    });
    mount();
    expect(await screen.findByText(rows[29].name)).toBeVisible();
    expect(sites).toHaveBeenCalledWith({ p: 0, page_size: 30 });
    await user.click(
      screen.getByRole('button', { name: messages.requestDesk.loadMore }),
    );
    expect(await screen.findByText(t.sitesError)).toBeVisible();
    expect(screen.getByText(rows[0].name)).toBeVisible();
    await user.click(
      screen.getByRole('button', { name: messages.common.retry }),
    );
    expect(await screen.findByText(rows[30].name)).toBeVisible();
    expect(screen.getAllByText(rows[29].name)).toHaveLength(1);
    expect(sites.mock.calls.map(([q]) => q)).toEqual([
      { p: 0, page_size: 30 },
      { p: 1, page_size: 30 },
      { p: 1, page_size: 30 },
    ]);
    expect(events).toHaveBeenCalledTimes(1);
    expect(
      screen.queryByRole('button', { name: messages.requestDesk.loadMore }),
    ).toBeNull();
  } finally {
    vi.unstubAllGlobals();
  }
});
