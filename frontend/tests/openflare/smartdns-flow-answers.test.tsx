import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createTranslator, NextIntlClientProvider } from 'next-intl';
import { expect, it, vi } from 'vitest';

import { FlowInspector } from '@/app/(main)/dns/smartdns/flow-inspector';
import {
  buildPolicyPayload,
  createPolicyDraft,
  routingKey,
} from '@/app/(main)/dns/smartdns/policies/editor/policy-draft';
import { SmartDNSPolicyEditor } from '@/app/(main)/dns/smartdns/policies/editor/policy-editor';
import { SmartDNSSimulatorDrawer } from '@/app/(main)/dns/smartdns/simulator-drawer';
import {
  CloudflareService,
  type CloudflareGroup,
  type CloudflareGroupDetail,
  nodeTagQueryKey,
  SmartDNSService,
  smartdnsQueryKey,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

vi.mock('@/app/(main)/dns/smartdns/policy-flow-editor', () => ({
  PolicyFlowEditor: () => null,
}));

vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams('id=7'),
  useRouter: () => ({ replace: vi.fn() }),
}));

it('ignores flow layout and labels but detects changes to a branch answer', () => {
  const draft = { ...createPolicyDraft(), mode: 'flow' as const };
  const key = () => routingKey(buildPolicyPayload(draft));
  const original = key();
  const branch = draft.graph.nodes.find((node) => node.data.cases)?.data
    .cases?.[0];
  if (!branch) throw new Error('Missing condition');
  branch.label = 'Regional';
  const action = draft.graph.nodes.find((node) => node.id === 'action-cn')!;
  action.position.x += 50;
  action.label = 'Local';
  expect(key()).toBe(original);
  action.data.ttl = 120;
  expect(key()).not.toBe(original);
});

it('loads only the summary for routing edits and hides cached impact after reverting', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  client.setQueryData([...smartdnsQueryKey, 'policy', 7], {
    ...buildPolicyPayload(createPolicyDraft()),
    id: 7,
    name: 'Shared',
  });
  const group = {
    id: 1,
    name: 'Regional',
    enabled: true,
    target_mode: 'smartdns',
    smartdns_policy_id: 7,
    member_count: 1,
  } as CloudflareGroup;
  const list = vi
    .spyOn(CloudflareService, 'listGroups')
    .mockResolvedValue([
      group,
      { ...group, id: 2, member_count: 2 },
      { ...group, id: 3, enabled: false },
      { ...group, id: 4, smartdns_policy_id: 8 },
    ]);
  const detail = vi.spyOn(CloudflareService, 'getGroup').mockImplementation(
    async (id) =>
      ({
        group: { ...group, id },
        members: [{ domain: `site${id}.example.com` }],
      }) as CloudflareGroupDetail,
  );
  try {
    render(
      <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
        <QueryClientProvider client={client}>
          <SmartDNSPolicyEditor />
        </QueryClientProvider>
      </NextIntlClientProvider>,
    );
    fireEvent.change(screen.getByTestId('sdns-pol-name'), {
      target: { value: 'Renamed' },
    });
    expect(list).not.toHaveBeenCalled();
    const ttl = screen.getByTestId('sdns-pol-ttl');
    fireEvent.change(ttl, { target: { value: '120' } });
    const toggle = await screen.findByTestId('policy-impact-toggle');
    const t = createTranslator({ locale: 'zh-CN', messages });
    expect(toggle.parentElement).toHaveTextContent(
      t('smartdns.policies.publishImpact', { groups: 2, domains: 3 }),
    );
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(detail).not.toHaveBeenCalled();
    const user = userEvent.setup();
    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    await waitFor(() =>
      expect(
        document.getElementById(toggle.getAttribute('aria-controls')!),
      ).toHaveTextContent('site2.example.com'),
    );
    expect(detail).toHaveBeenCalledTimes(2);
    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.change(ttl, { target: { value: '60' } });
    expect(screen.queryByTestId('policy-impact-toggle')).toBeNull();
  } finally {
    list.mockRestore();
    detail.mockRestore();
  }
});

it('keeps answer overrides on their own action nodes and omits cleared values', async () => {
  HTMLElement.prototype.scrollIntoView ??= vi.fn();
  HTMLElement.prototype.hasPointerCapture ??= vi.fn(() => false);
  HTMLElement.prototype.releasePointerCapture ??= vi.fn();
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  queryClient.setQueryData(nodeTagQueryKey, []);
  queryClient.setQueryData(
    ['openflare', 'nodes', 'all'],
    [{ node_id: 'us-cn2', name: 'US CN2', node_type: 'edge_node' }],
  );
  let draft = { ...createPolicyDraft(), mode: 'flow' as const };
  let selected = 'action-cn';
  const user = userEvent.setup();
  const view = () => (
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <QueryClientProvider client={queryClient}>
        <FlowInspector
          key={selected}
          graph={draft.graph}
          node={draft.graph.nodes.find((node) => node.id === selected)}
          onGraphChange={(update) => {
            draft = { ...draft, graph: update(draft.graph) };
            rendered.rerender(view());
          }}
          onConnect={vi.fn()}
          onSelectEdge={vi.fn()}
          onRemoveSelection={vi.fn()}
        />
      </QueryClientProvider>
    </NextIntlClientProvider>
  );
  const rendered = render(view());
  const maxAnswers = () =>
    screen.getByRole('spinbutton', {
      name: messages.smartdns.policies.maxAnswers,
    });
  const ttl = () =>
    screen.getByRole('spinbutton', {
      name: messages.smartdns.policies.ttlLabel,
    });

  expect(maxAnswers()).toHaveValue(null);
  await user.type(maxAnswers(), '3');
  await user.type(ttl(), '120');
  await user.click(
    screen.getByRole('switch', { name: messages.smartdns.flow.enableBackup }),
  );
  const backup = within(
    screen.getByRole('group', { name: messages.smartdns.flow.backupPool }),
  );
  await user.click(
    backup.getByRole('button', { name: messages.smartdns.flow.filterNodes }),
  );
  await user.click(screen.getByRole('option', { name: /US CN2/ }));
  await user.keyboard('{Escape}');
  await user.type(
    backup.getByRole('spinbutton', {
      name: messages.smartdns.policies.ttlLabel,
    }),
    '30',
  );
  await user.click(
    backup.getByRole('switch', {
      name: messages.smartdns.flow.overloadOverflow,
    }),
  );
  selected = 'action-default';
  rendered.rerender(view());
  expect(maxAnswers()).toHaveValue(null);
  expect(ttl()).toHaveValue(null);
  await user.type(maxAnswers(), '1');
  await user.type(ttl(), '9');
  expect(ttl()).toHaveAttribute('aria-invalid', 'true');
  await user.clear(ttl());
  expect(ttl()).toHaveAttribute('aria-invalid', 'false');

  const payload = JSON.parse(JSON.stringify(buildPolicyPayload(draft)));
  const actions = payload.config.graph.nodes.filter(
    (node: { type: string }) => node.type === 'action',
  );
  expect(actions[0].data).toMatchObject({ max_answers: 3, ttl: 120 });
  expect(actions[0].data.backup).toMatchObject({
    filters: { node_ids: ['us-cn2'] },
    ttl: 30,
    overflow: true,
  });
  expect(actions[1].data.max_answers).toBe(1);
  expect(actions[1].data).not.toHaveProperty('ttl');
  expect(actions[1].data).not.toHaveProperty('backup');
  expect(payload).toMatchObject({ max_answers: 1, ttl: 60 });

  selected = 'action-cn';
  rendered.rerender(view());
  await user.click(screen.getByTestId('flow-outcome'));
  await user.click(screen.getByTestId('flow-outcome-cname'));
  await user.type(screen.getByTestId('flow-cname-target'), 'cdn.example.net');
  const savedAction = () =>
    JSON.parse(
      JSON.stringify(buildPolicyPayload(draft)),
    ).config.graph.nodes.find((node: { id: string }) => node.id === selected)
      .data;
  expect(savedAction()).toEqual({ target_cname: 'cdn.example.net', ttl: 120 });
  await user.click(screen.getByTestId('flow-outcome'));
  await user.click(screen.getByTestId('flow-outcome-empty'));
  expect(savedAction()).toEqual({ no_data: true });
  selected = 'cond-1';
  rendered.rerender(view());
  await user.click(
    screen.getByRole('button', { name: messages.smartdns.flow.addMatch }),
  );
  const matchFields = screen.getAllByRole('combobox', {
    name: messages.smartdns.flow.matchField,
  });
  await user.click(matchFields[1]);
  await user.click(
    screen.getByRole('option', {
      name: messages.smartdns.flow.matchFields.asn_name,
    }),
  );
  await user.click(
    screen.getByRole('combobox', {
      name: messages.smartdns.flow.matchOperator,
    }),
  );
  await user.click(
    screen.getByRole('option', { name: messages.smartdns.flow.regex }),
  );
  await user.type(
    screen.getByRole('textbox', { name: messages.smartdns.flow.matchValue }),
    '(?i)chinanet',
  );
  expect(
    buildPolicyPayload(draft).config.graph?.nodes[1].data.cases?.[0],
  ).toMatchObject({
    condition: '',
    match: [
      { field: 'country', values: ['CN'] },
      { field: 'asn_name', operator: 'regex', values: ['(?i)chinanet'] },
    ],
  });
});

it('simulates both address families and renders the actual CNAME on the access host', async () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  queryClient.setQueryData(
    [...smartdnsQueryKey, 'policies'],
    [{ id: 7, name: 'Draft', enabled: false }],
  );
  const simulate = vi
    .spyOn(SmartDNSService, 'simulate')
    .mockImplementation(async (input) => ({
      qtype: input.qtype,
      domain: 'global.sdns.example.com',
      client: {
        client_ip: input.client_ip,
        client_prefix: '223.5.5.0/24',
        asn: 0,
        ip_family: 'ipv4',
        country_iso: '',
        geo_accuracy_km: 0,
        geo_source: 'unknown',
      },
      selection: {
        policy_id: 7,
        policy_name: 'Draft',
        mode: 'smart',
        record_type: 'CNAME',
        cname_target: 'abc.cdn.example.net',
        ttl: 90,
        answers: [],
        candidates: [],
        matched_nodes: ['alias'],
        matched_conditions: [],
        fallback_used: false,
        hysteresis_applied: false,
      },
    }));
  try {
    render(
      <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
        <QueryClientProvider client={queryClient}>
          <SmartDNSSimulatorDrawer
            open
            onOpenChange={vi.fn()}
            initialPolicyId={7}
          />
        </QueryClientProvider>
      </NextIntlClientProvider>,
    );
    await userEvent.setup().click(screen.getByTestId('dns-simulate'));
    for (const qtype of ['A', 'AAAA']) {
      const result = await screen.findByTestId('dns-answer-' + qtype);
      expect(result).toHaveTextContent('global.sdns.example.com');
      expect(result).toHaveTextContent('abc.cdn.example.net');
      expect(result).toHaveTextContent('TTL 90s');
      expect(simulate).toHaveBeenCalledWith(
        expect.objectContaining({ qtype, policy_id: 7 }),
      );
    }
  } finally {
    simulate.mockRestore();
  }
});
