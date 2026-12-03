import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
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
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  queryClient.setQueryData(nodeTagQueryKey, []);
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
  expect(actions[1].data.max_answers).toBe(1);
  expect(actions[1].data).not.toHaveProperty('ttl');
  expect(payload).toMatchObject({ max_answers: 1, ttl: 60 });
});
