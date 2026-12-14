import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import AttackProtectionPage from '@/app/(main)/attack-protection/page';
import AttackProtectionEditorPage from '@/app/(main)/attack-protection/editor/page';
import { AttackGroupSelect } from '@/app/(main)/waf/rules/editor/components/attack-group-select';
import type { RequestWhitelistEntry } from '@/lib/services/openflare/attack-types';
import { WafService } from '@/lib/services/openflare/waf.service';
import messages from '@/messages/fragments/attack.zh-CN.json';

afterEach(() => vi.restoreAllMocks());

const replace = vi.fn();
let params = new URLSearchParams();
vi.mock('next/navigation', () => ({
  useRouter: () => ({ replace }),
  useSearchParams: () => params,
}));

function fixture(client: QueryClient, page: ReactNode) {
  return (
    <NextIntlClientProvider
      locale='zh-CN'
      timeZone='UTC'
      messages={{
        ...messages,
        runtime: {
          ui_closeLabel: '关闭',
          loading_d04fcbda: '正在加载',
          fetching_data_9ac5e428: '正在获取数据',
        },
      }}
    >
      <QueryClientProvider client={client}>{page}</QueryClientProvider>
    </NextIntlClientProvider>
  );
}

it('lets editors override individual rules and save them with the category levels', async () => {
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
  vi.spyOn(WafService, 'listAttackGroups').mockResolvedValue([stored]);
  vi.spyOn(WafService, 'listRequestWhitelist').mockResolvedValue([]);
  const save = vi
    .spyOn(WafService, 'saveAttackGroup')
    .mockResolvedValue(stored);
  const client = new QueryClient();
  const user = userEvent.setup();
  const { rerender } = render(fixture(client, <AttackProtectionPage />));

  await user.click(screen.getByTestId('attack-protection-catalog-trigger'));
  let dialog = within(screen.getByTestId('attack-catalog-dialog'));
  const searchInput = dialog.getByTestId('attack-catalog-search');
  await user.click(searchInput);
  await user.paste('934110');
  const rule934110 = dialog.getByTestId('attack-catalog-rule-934110');
  expect(rule934110).toBeVisible();
  expect(rule934110).toHaveTextContent('934110');
  expect(rule934110).toHaveTextContent(messages.attackLogs.rules['934110']);
  expect(rule934110).toHaveTextContent(
    messages.attackProtection.categories.ssrf,
  );
  await user.clear(searchInput);
  await user.paste('11071');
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
  params = new URLSearchParams('id=42');
  rerender(fixture(client, <AttackProtectionEditorPage />));
  expect(screen.getByTestId('attack-protection-back-link')).toHaveAttribute(
    'href',
    '/attack-protection',
  );
  const categoryRulesTrigger = screen.getByTestId(
    'attack-category-rules-generic_injection',
  );
  expect(categoryRulesTrigger).toHaveTextContent('5');
  await user.click(categoryRulesTrigger);
  dialog = within(screen.getByTestId('attack-catalog-dialog'));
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

  await user.clear(thresholdInput);
  await user.type(thresholdInput, '0');
  expect(saveButton).toBeDisabled();
  expect(screen.getByTestId('attack-group-threshold-error')).toBeVisible();

  await user.clear(thresholdInput);
  await user.type(thresholdInput, '120');
  expect(saveButton).toBeEnabled();

  await user.click(screen.getByTestId('attack-group-catalog-trigger'));
  dialog = within(screen.getByTestId('attack-catalog-dialog'));
  expect(dialog.getByTestId('attack-catalog-description')).toHaveTextContent(
    /120/,
  );
  await user.keyboard('{Escape}');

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
