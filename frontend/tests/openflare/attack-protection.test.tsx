import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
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

  await user.click(screen.getByRole('button', { name: '检测规则目录' }));
  let dialog = within(screen.getByRole('dialog'));
  await user.click(dialog.getByRole('textbox'));
  await user.paste('934110');
  expect(dialog.getByText('934110')).toBeVisible();
  expect(dialog.getByText(messages.attackLogs.rules['934110'])).toBeVisible();
  expect(dialog.getByText('服务端请求伪造（SSRF）')).toBeVisible();
  await user.clear(dialog.getByRole('textbox'));
  await user.paste('11071');
  expect(dialog.getByText('11071')).toBeVisible();
  expect(dialog.getByText('扩展规则')).toBeVisible();
  expect(dialog.queryByText('PLnull')).not.toBeInTheDocument();
  expect(dialog.getByText('严重 · +80')).toBeVisible();
  expect(
    dialog.queryByRole('combobox', { name: '规则 934110 的应用状态' }),
  ).not.toBeInTheDocument();
  await user.keyboard('{Escape}');

  expect(screen.getByRole('link', { name: '新建规则组' })).toHaveAttribute(
    'href',
    '/attack-protection/editor',
  );
  const edit = await screen.findByRole('link', { name: '编辑' });
  expect(edit).toHaveAttribute('href', '/attack-protection/editor?id=42');
  params = new URLSearchParams('id=42');
  rerender(fixture(client, <AttackProtectionEditorPage />));
  expect(screen.getByRole('link', { name: '返回攻击防护' })).toHaveAttribute(
    'href',
    '/attack-protection',
  );
  await user.click(screen.getByRole('button', { name: '5 条运行中' }));
  dialog = within(screen.getByRole('dialog'));
  const base = dialog.getByRole('combobox', { name: '规则 934100 的应用状态' });
  const extended = dialog.getByRole('combobox', {
    name: '规则 934101 的应用状态',
  });
  expect(base).toHaveTextContent('记录');
  expect(extended).toHaveTextContent('关闭');

  HTMLElement.prototype.scrollIntoView ??= vi.fn();
  base.focus();
  await user.keyboard('{Enter}');
  await user.click(
    screen.getByRole('option', { name: '沿用类别设置（开启）' }),
  );
  expect(base).toHaveTextContent('开启');

  extended.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByRole('option', { name: '开启' }));
  await user.keyboard('{Escape}');
  expect(screen.getByRole('button', { name: '6 条运行中' })).toBeVisible();
  const saveButton = screen.getByRole('button', { name: '保存' });
  const thresholdInput = screen.getByLabelText('拦截阈值');
  expect(thresholdInput).toHaveValue(70);

  await user.clear(thresholdInput);
  await user.type(thresholdInput, '0');
  expect(saveButton).toBeDisabled();
  expect(screen.getByText('请输入 1 至 1000 之间的整数。')).toBeVisible();

  await user.clear(thresholdInput);
  await user.type(thresholdInput, '120');
  expect(saveButton).toBeEnabled();

  await user.click(screen.getByRole('button', { name: '检测规则目录' }));
  dialog = within(screen.getByRole('dialog'));
  expect(dialog.getByText(/拦截边界：120/)).toBeVisible();
  await user.keyboard('{Escape}');

  const category = screen.getByRole('combobox', { name: '通用代码与注入' });
  category.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByRole('option', { name: '必要防护' }));
  expect(screen.getByRole('button', { name: '5 条运行中' })).toBeVisible();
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

  await user.click(screen.getByRole('button', { name: '添加白名单' }));
  const dialog = within(screen.getByRole('dialog'));
  await user.type(
    dialog.getByRole('textbox', { name: '匹配域名' }),
    saved.domain,
  );
  const mode = dialog.getByRole('combobox', { name: '路径匹配方式' });
  mode.focus();
  await user.keyboard('{Enter}');
  await user.click(screen.getByRole('option', { name: '后缀' }));
  await user.type(
    dialog.getByRole('textbox', { name: '匹配路径' }),
    saved.path,
  );
  await user.click(dialog.getByRole('button', { name: '保存' }));
  expect(save).toHaveBeenCalledWith(
    { domain: saved.domain, path_match: 'suffix', path: saved.path },
    undefined,
  );
  expect(await screen.findByRole('cell', { name: saved.domain })).toBeVisible();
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

  expect(await screen.findByText(/达到规则组拦截阈值（140）/)).toBeVisible();
});
