import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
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
    enabled: true,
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

function renderInspector(selected: string) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  queryClient.setQueryData(nodeTagQueryKey, []);
  queryClient.setQueryData(
    ['openflare', 'nodes', 'all'],
    [{ node_id: 'us-cn2', name: 'US CN2', node_type: 'edge_node' }],
  );
  let draft = { ...createPolicyDraft(), mode: 'flow' as const };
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
  return {
    payload: () => buildPolicyPayload(draft),
    selectNode(id: string) {
      selected = id;
      rendered.rerender(view());
    },
  };
}

function renderActionWithOverrides() {
  const inspector = renderInspector('action-cn');
  const maxAnswers = screen.getByTestId('sdns-flow-primary-max_answers');
  expect(maxAnswers).toHaveValue(null);
  fireEvent.change(maxAnswers, { target: { value: '3' } });
  fireEvent.change(screen.getByTestId('sdns-flow-primary-ttl'), {
    target: { value: '120' },
  });
  fireEvent.click(document.getElementById('sdns-flow-backup')!);
  return inspector;
}

it('keeps answer overrides on their own action nodes and omits cleared values', async () => {
  const user = userEvent.setup();
  const inspector = renderActionWithOverrides();
  fireEvent.click(document.getElementById('sdns-flow-backup-pool-nodes')!);
  const option = screen.getByRole('option');
  expect(option).toHaveTextContent('US CN2');
  fireEvent.click(option);
  await user.keyboard('{Escape}');
  fireEvent.change(screen.getByTestId('sdns-flow-backup-pool-ttl'), {
    target: { value: '30' },
  });
  fireEvent.click(document.getElementById('sdns-flow-overflow')!);
  inspector.selectNode('action-default');
  const defaultMaxAnswers = screen.getByTestId('sdns-flow-primary-max_answers');
  const defaultTTL = screen.getByTestId('sdns-flow-primary-ttl');
  expect(defaultMaxAnswers).toHaveValue(null);
  expect(defaultTTL).toHaveValue(null);
  fireEvent.change(defaultMaxAnswers, { target: { value: '1' } });
  fireEvent.change(defaultTTL, { target: { value: '9' } });
  expect(defaultTTL).toHaveAttribute('aria-invalid', 'true');
  fireEvent.change(defaultTTL, { target: { value: '' } });
  expect(defaultTTL).toHaveAttribute('aria-invalid', 'false');

  const payload = JSON.parse(JSON.stringify(inspector.payload()));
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
});

it('keeps only the TTL for CNAME and drops overrides for an empty answer', async () => {
  const user = userEvent.setup();
  const inspector = renderActionWithOverrides();
  await user.click(screen.getByTestId('flow-outcome'));
  await user.click(screen.getByTestId('flow-outcome-cname'));
  fireEvent.change(screen.getByTestId('flow-cname-target'), {
    target: { value: 'cdn.example.net' },
  });
  const savedAction = () =>
    JSON.parse(JSON.stringify(inspector.payload())).config.graph.nodes.find(
      (node: { id: string }) => node.id === 'action-cn',
    ).data;
  expect(savedAction()).toEqual({ target_cname: 'cdn.example.net', ttl: 120 });
  await user.click(screen.getByTestId('flow-outcome'));
  await user.click(screen.getByTestId('flow-outcome-empty'));
  expect(savedAction()).toEqual({ no_data: true });
});

it('preserves country matching when adding an ASN name expression', async () => {
  const user = userEvent.setup();
  const inspector = renderInspector('cond-1');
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
  fireEvent.change(
    document.getElementById('sdns-flow-match-case-cn-1-value')!,
    {
      target: { value: '(?i)chinanet' },
    },
  );
  expect(
    inspector.payload().config.graph?.nodes[1].data.cases?.[0],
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

it('fills the simulator client IP from a preset and keeps manual edits', async () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  queryClient.setQueryData([...smartdnsQueryKey, 'policies'], []);
  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <QueryClientProvider client={queryClient}>
        <SmartDNSSimulatorDrawer open onOpenChange={vi.fn()} />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByTestId('sim-client-ip-preset'));
  await user.click(screen.getByTestId('sim-client-ip-preset-1.1.1.1'));
  expect(screen.getByTestId('sim-client-ip')).toHaveValue('1.1.1.1');
  fireEvent.change(screen.getByTestId('sim-client-ip'), {
    target: { value: '203.0.113.7' },
  });
  expect(screen.getByTestId('sim-client-ip')).toHaveValue('203.0.113.7');
});
