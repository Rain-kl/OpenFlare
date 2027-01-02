import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createTranslator, NextIntlClientProvider } from 'next-intl';
import { beforeEach, expect, it, vi } from 'vitest';

import {
  buildPolicyPayload,
  createPolicyCopyDraft,
  createPolicyDraft,
} from '@/app/(main)/dns/smartdns/policies/editor/policy-draft';
import { SmartDNSPolicyEditor } from '@/app/(main)/dns/smartdns/policies/editor/policy-editor';
import { SmartDNSPolicyList } from '@/app/(main)/dns/smartdns/policy-list';
import {
  CloudflareService,
  type SmartDNSPolicy,
  SmartDNSService,
  smartdnsQueryKey,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

const replaceMock = vi.fn();

vi.mock('@/app/(main)/dns/smartdns/policy-flow-editor', () => ({
  PolicyFlowEditor: () => null,
}));

vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams('copyFrom=7'),
  useRouter: () => ({ replace: replaceMock, push: vi.fn() }),
}));

beforeEach(() => {
  vi.restoreAllMocks();
  replaceMock.mockReset();
});

function makeSourcePolicy(
  overrides: Partial<SmartDNSPolicy> = {},
): SmartDNSPolicy {
  const baseDraft = { ...createPolicyDraft(), mode: 'flow' as const };
  return {
    ...buildPolicyPayload(baseDraft),
    id: 7,
    name: 'ESA Split',
    description: 'Domestic ESA, overseas Cloudflare',
    scope_type: 'domains',
    scope_domains: ['app.example.com'],
    strategy_type: 'custom',
    priority: 50,
    ttl: 120,
    max_answers: 2,
    enabled: true,
    is_default: true,
    revision: 3,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-02T00:00:00Z',
    config: {
      ...buildPolicyPayload(baseDraft).config,
      filters: { node_ids: ['node-a'], countries: ['CN'], tags: ['edge'] },
    },
    ...overrides,
  };
}

it('starts new policies disabled and preserves the enabled state when editing', () => {
  expect(createPolicyDraft().enabled).toBe(false);
  expect(createPolicyDraft(makeSourcePolicy({ enabled: true })).enabled).toBe(
    true,
  );
  expect(createPolicyDraft(makeSourcePolicy({ enabled: false })).enabled).toBe(
    false,
  );
});

it('creates an isolated disabled copy draft and respects the 128-character name limit', () => {
  const source = makeSourcePolicy({ name: `${'策'.repeat(126)} ` });
  const copy = createPolicyCopyDraft(source, '（副本）');
  expect(copy.enabled).toBe(false);
  expect(Array.from(copy.name).length).toBe(128);
  expect(copy.name.endsWith('（副本）')).toBe(true);
  expect(copy.graph).not.toBe(source.config.graph);
  copy.graph.nodes[0].label = 'Changed';
  expect(source.config.graph?.nodes[0].label).not.toBe('Changed');

  const payload = buildPolicyPayload(
    copy,
    undefined,
    source.config.filters.node_ids,
  );
  expect(payload.is_default).toBe(false);
  expect(payload.enabled).toBe(false);
  expect(payload.config.filters.node_ids).toEqual(['node-a']);
});

it('renders clone links for both default and non-default policies', () => {
  const policies = [
    makeSourcePolicy({ id: 1, name: 'Default', is_default: true }),
    makeSourcePolicy({ id: 2, name: 'Custom', is_default: false }),
  ];
  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <SmartDNSPolicyList
        policies={policies}
        onSimulate={vi.fn()}
        onSetDefault={vi.fn()}
        onDelete={vi.fn()}
      />
    </NextIntlClientProvider>,
  );
  expect(screen.getByTestId('policy-clone-1')).toHaveAttribute(
    'href',
    '/dns/smartdns/policies/editor?copyFrom=1',
  );
  expect(screen.getByTestId('policy-clone-2')).toHaveAttribute(
    'href',
    '/dns/smartdns/policies/editor?copyFrom=2',
  );
});

it('loads copyFrom into create mode and submits createPolicy with is_default cleared and node_ids preserved', async () => {
  const source = makeSourcePolicy();
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const getSpy = vi
    .spyOn(SmartDNSService, 'getPolicy')
    .mockResolvedValue(source);
  const createSpy = vi
    .spyOn(SmartDNSService, 'createPolicy')
    .mockResolvedValue({ ...source, id: 8, is_default: false, enabled: false });
  const updateSpy = vi.spyOn(SmartDNSService, 'updatePolicy');
  const impactSpy = vi.spyOn(CloudflareService, 'listGroups');

  render(
    <NextIntlClientProvider locale='zh-CN' messages={messages} timeZone='UTC'>
      <QueryClientProvider client={client}>
        <SmartDNSPolicyEditor />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );

  const t = createTranslator({ locale: 'zh-CN', messages });
  const nameInput = await screen.findByTestId('sdns-pol-name');
  expect(getSpy).toHaveBeenCalledWith(7);
  expect(nameInput).toHaveValue(
    `${source.name}${t('smartdns.policies.copyNameSuffix')}`,
  );
  expect(impactSpy).not.toHaveBeenCalled();

  const user = userEvent.setup();
  await user.click(screen.getByTestId('sdns-pol-save'));

  await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
  expect(updateSpy).not.toHaveBeenCalled();
  const [submitted] = createSpy.mock.calls[0];
  expect(submitted.is_default).toBe(false);
  expect(submitted.enabled).toBe(false);
  expect(submitted.scope_domains).toEqual(['app.example.com']);
  expect(submitted.config.filters.node_ids).toEqual(['node-a']);
  expect(submitted.config.graph).toEqual(source.config.graph);
  expect(client.getQueryData([...smartdnsQueryKey, 'policy', 8])).toBeTruthy();
  expect(replaceMock).toHaveBeenCalledWith('/dns/smartdns#policies');
});
