import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { expect, it, vi } from 'vitest';

import { FlowInspector } from '@/app/(main)/dns/smartdns/flow-inspector';
import {
  buildPolicyPayload,
  createPolicyDraft,
} from '@/app/(main)/dns/smartdns/policies/editor/policy-draft';
import { nodeTagQueryKey } from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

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
