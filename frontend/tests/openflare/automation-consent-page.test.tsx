import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MotionConfig } from 'motion/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';

import { AutomationConsentPage } from '@/components/auth/automation-consent-page';
import automationMessages from '@/messages/fragments/automation.zh-CN.json';

const messages = {
  ...automationMessages,
  runtime: {
    ui_loadingLabel: '加载中',
  },
};

vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams(),
}));

afterEach(() => {
  window.history.replaceState(null, '', '/');
  vi.unstubAllGlobals();
});

function renderConsent(scopes: string[]) {
  window.history.replaceState(null, '', '/automation/authorize#intent=test');
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        client_name: 'OpenFlare CLI',
        redirect_uri: 'http://127.0.0.1/callback',
        scopes,
      }),
    }),
  );

  render(
    <MotionConfig reducedMotion='always'>
      <NextIntlClientProvider locale='zh-CN' timeZone='UTC' messages={messages}>
        <QueryClientProvider client={new QueryClient()}>
          <AutomationConsentPage />
        </QueryClientProvider>
      </NextIntlClientProvider>
    </MotionConfig>,
  );
}

it('selects only the requested scopes in each enabled permission group', async () => {
  renderConsent(['sites:write', 'connection:read', 'sites:read']);
  const user = userEvent.setup();
  const read = await screen.findByRole('switch', { name: '读取权限' });
  const write = screen.getByRole('switch', { name: '写入权限' });
  const confirm = screen.getByRole('button', { name: '确认授权' });
  const form = confirm.closest('form')!;

  expect(read).not.toBeChecked();
  expect(write).not.toBeChecked();
  expect(confirm).toBeDisabled();
  expect(new FormData(form).get('scope')).toBe('');

  const readToggle = screen.getByRole('button', { name: '读取权限' });
  const writeToggle = screen.getByRole('button', { name: '写入权限' });
  expect(readToggle).toHaveAttribute('aria-expanded', 'false');
  expect(writeToggle).toHaveAttribute('aria-expanded', 'false');
  expect(screen.queryByText('查看连接信息')).not.toBeInTheDocument();
  expect(
    screen.queryByText('创建、修改和删除站点、域名、源站、证书与 DNS 账户'),
  ).not.toBeInTheDocument();

  await user.click(readToggle);
  const readDetails = screen.getByRole('region', { name: '读取权限' });
  expect(readToggle).toHaveAttribute('aria-expanded', 'true');
  expect(writeToggle).toHaveAttribute('aria-expanded', 'false');
  expect(within(readDetails).getAllByRole('listitem')).toHaveLength(2);

  await user.click(writeToggle);
  const writeDetails = screen.getByRole('region', { name: '写入权限' });
  expect(within(writeDetails).getByRole('listitem')).toHaveTextContent(
    '创建、修改和删除站点、域名、源站、证书与 DNS 账户',
  );
  expect(new FormData(form).get('scope')).toBe('');

  await user.click(read);
  expect(new FormData(form).get('scope')).toBe('connection:read sites:read');
  expect(confirm).toBeEnabled();

  await user.click(readToggle);
  expect(readToggle).toHaveAttribute('aria-expanded', 'false');
  expect(writeToggle).toHaveAttribute('aria-expanded', 'true');
  expect(read).toBeChecked();

  await user.click(write);
  expect(new FormData(form).get('scope')).toBe(
    'sites:write connection:read sites:read',
  );

  await user.click(read);
  expect(new FormData(form).get('scope')).toBe('sites:write');
  expect(write).toBeChecked();

  await user.click(write);
  expect(confirm).toBeDisabled();
});

it('only displays groups with requested permissions', async () => {
  renderConsent(['nodes:read']);
  await waitFor(() => {
    expect(screen.getByRole('switch', { name: '读取权限' })).toBeVisible();
  });
  expect(
    screen.queryByRole('switch', { name: '写入权限' }),
  ).not.toBeInTheDocument();
});
