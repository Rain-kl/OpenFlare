import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import AttackProtectionPage from '@/app/(main)/attack-protection/page';
import AttackProtectionEditorPage from '@/app/(main)/attack-protection/editor/page';
import { AttackGroupSelect } from '@/app/(main)/waf/rules/editor/components/attack-group-select';
import type { RequestWhitelistEntry } from '@/lib/services/openflare/attack-types';
import { WafService } from '@/lib/services/openflare/waf.service';
import messages from '@/messages/zh-CN.json';

const replace = vi.fn();
let params = new URLSearchParams();

afterEach(() => {
  params = new URLSearchParams();
  vi.restoreAllMocks();
});
vi.mock('next/navigation', () => ({
  useRouter: () => ({ replace }),
  useSearchParams: () => params,
}));

function fixture(client: QueryClient, page: ReactNode) {
  return (
    <NextIntlClientProvider locale='zh-CN' timeZone='UTC' messages={messages}>
      <QueryClientProvider client={client}>{page}</QueryClientProvider>
    </NextIntlClientProvider>
  );
}

const stored = {
  id: 42,
  name: '平衡',
  block_threshold: 70,
  levels: {
    generic_injection: 'balanced' as const,
    // Retired fields from earlier releases must be stripped cleanly when re-saved.
    ...({ asp_injection: 'balanced' } as Record<string, unknown>),
  },
  rule_overrides: {
    934100: 'observe' as const,
    11131: 'enabled' as const,
  },
  updated_at: '2026-11-20T08:00:00Z',
};

it('searches the read-only rule catalog and links to the group editor', async () => {
  vi.spyOn(WafService, 'listAttackGroups').mockResolvedValue([stored]);
  vi.spyOn(WafService, 'listRequestWhitelist').mockResolvedValue([]);
  const user = userEvent.setup();
  render(fixture(new QueryClient(), <AttackProtectionPage />));

  await user.click(screen.getByTestId('attack-protection-catalog-trigger'));
  const dialog = within(screen.getByTestId('attack-catalog-dialog'));
  const searchInput = dialog.getByTestId('attack-catalog-search');
  fireEvent.change(searchInput, { target: { value: '934110' } });
  const rule934110 = dialog.getByTestId('attack-catalog-rule-934110');
  expect(rule934110).toBeVisible();
  expect(rule934110).toHaveTextContent('934110');
  expect(rule934110).toHaveTextContent(messages.attackLogs.rules['934110']);
  expect(rule934110).toHaveTextContent(
    messages.attackProtection.categories.ssrf,
  );
  fireEvent.change(searchInput, { target: { value: '11071' } });
  const rule11071 = dialog.getByTestId('attack-catalog-rule-11071');
  expect(rule11071).toBeVisible();
  expect(rule11071).toHaveTextContent('11071');
  expect(rule11071).toHaveTextContent(
    messages.attackProtection.catalog.supplemental,
  );
  expect(rule11071).not.toHaveTextContent('PLnull');
  expect(rule11071).toHaveTextContent(/\+80/);
  expect(
    dialog.queryByTestId('attack-rule-action-934110'),
  ).not.toBeInTheDocument();
  await user.keyboard('{Escape}');

  expect(screen.getByTestId('attack-protection-create-link')).toHaveAttribute(
    'href',
    '/attack-protection/editor',
  );
  const edit = await screen.findByTestId('attack-group-edit-42');
  expect(edit).toHaveAttribute('href', '/attack-protection/editor?id=42');
});

it('lets editors override individual rules and save them with the category levels', async () => {
  vi.spyOn(WafService, 'listAttackGroups').mockResolvedValue([stored]);
  const save = vi
    .spyOn(WafService, 'saveAttackGroup')
    .mockResolvedValue(stored);
  const user = userEvent.setup();
  params = new URLSearchParams('id=42');
  render(fixture(new QueryClient(), <AttackProtectionEditorPage />));
  expect(screen.getByTestId('attack-protection-back-link')).toHaveAttribute(
    'href',
    '/attack-protection',
  );
  const categoryRulesTrigger = await screen.findByTestId(
    'attack-category-rules-generic_injection',
  );
  expect(categoryRulesTrigger).toHaveTextContent('5');
  await user.click(categoryRulesTrigger);
  const dialog = within(screen.getByTestId('attack-catalog-dialog'));
  const base = dialog.getByTestId('attack-rule-action-934100');
  const extended = dialog.getByTestId('attack-rule-action-934101');
  expect(base).toHaveTextContent(messages.attackProtection.ruleActions.observe);
  expect(extended).toHaveTextContent(messages.attackProtection.ruleActions.off);

  base.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByTestId('attack-rule-action-inherit'));
  expect(base).toHaveTextContent(messages.attackProtection.ruleActions.enabled);

  extended.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByTestId('attack-rule-action-option-enabled'));
  await user.keyboard('{Escape}');
  expect(
    screen.getByTestId('attack-category-rules-generic_injection'),
  ).toHaveTextContent('6');
  const saveButton = screen.getByTestId('attack-group-save-button');
  const thresholdInput = screen.getByTestId('attack-group-threshold-input');
  expect(thresholdInput).toHaveValue(70);

  fireEvent.change(thresholdInput, { target: { value: '0' } });
  expect(saveButton).toBeDisabled();
  expect(screen.getByTestId('attack-group-threshold-error')).toBeVisible();

  fireEvent.change(thresholdInput, { target: { value: '120' } });
  expect(saveButton).toBeEnabled();

  const category = screen.getByTestId(
    'attack-category-level-generic_injection',
  );
  category.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByTestId('attack-level-option-essential'));
  expect(
    screen.getByTestId('attack-category-rules-generic_injection'),
  ).toHaveTextContent('5');
  await user.click(saveButton);
  expect(save).toHaveBeenCalledWith(
    {
      name: '平衡',
      levels: { generic_injection: 'essential' },
      rule_overrides: { 934101: 'enabled' },
      block_threshold: 120,
    },
    42,
  );
}, 10_000);

it('shows the edited block threshold in the full rule catalog', async () => {
  const user = userEvent.setup();
  render(fixture(new QueryClient(), <AttackProtectionEditorPage />));
  fireEvent.change(screen.getByTestId('attack-group-threshold-input'), {
    target: { value: '120' },
  });
  await user.click(screen.getByTestId('attack-group-catalog-trigger'));
  expect(screen.getByTestId('attack-catalog-description')).toHaveTextContent(
    /120/,
  );
  await user.keyboard('{Escape}');
}, 10_000);

it('adds a global domain and path exemption from the attack protection page', async () => {
  vi.spyOn(WafService, 'listAttackGroups').mockResolvedValue([]);
  const saved: RequestWhitelistEntry = {
    id: 3,
    domain: '*.example.test',
    path_match: 'suffix',
    path: '.webp',
  };
  vi.spyOn(WafService, 'listRequestWhitelist')
    .mockResolvedValueOnce([])
    .mockResolvedValue([saved]);
  const save = vi
    .spyOn(WafService, 'saveRequestWhitelistEntry')
    .mockResolvedValue(saved);
  const user = userEvent.setup();
  render(fixture(new QueryClient(), <AttackProtectionPage />));

  await user.click(screen.getByTestId('whitelist-add-button'));
  const dialog = within(screen.getByTestId('whitelist-dialog'));
  await user.type(dialog.getByTestId('whitelist-domain-input'), saved.domain);
  const mode = dialog.getByTestId('whitelist-path-match-trigger');
  mode.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByTestId('whitelist-path-match-option-suffix'));
  await user.type(dialog.getByTestId('whitelist-path-input'), saved.path);
  await user.click(dialog.getByTestId('whitelist-save-button'));
  expect(save).toHaveBeenCalledWith(
    { domain: saved.domain, path_match: 'suffix', path: saved.path },
    undefined,
  );
  expect(await screen.findByTestId('whitelist-domain-3')).toHaveTextContent(
    saved.domain,
  );
});

it('displays selected group custom block threshold in WAF node branch description', async () => {
  vi.spyOn(WafService, 'listAttackGroups').mockResolvedValue([
    {
      id: 7,
      name: '宽松防误报',
      block_threshold: 140,
      levels: { sql_injection: 'balanced' },
      updated_at: '2026-12-14T00:00:00Z',
    },
  ]);

  render(
    fixture(
      new QueryClient(),
      <AttackGroupSelect
        node={{
          id: 'inspect',
          type: 'security_check',
          position: { x: 0, y: 0 },
          config: { attack_group_id: 7 },
        }}
        onChange={vi.fn()}
      />,
    ),
  );

  await waitFor(() => {
    expect(
      screen.getByTestId('attack-group-branches-description'),
    ).toHaveTextContent(/140/);
  });
});
