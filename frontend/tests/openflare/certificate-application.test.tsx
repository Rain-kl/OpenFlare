import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { beforeEach, expect, it, vi } from 'vitest';

import { CertificateApplyDialog } from '@/app/(main)/websites/components/certificate-apply-dialog';
import {
  DnsAccountService,
  TlsCertificateService,
  type DnsAccountItem,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

function renderApplication() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  render(
    <NextIntlClientProvider
      locale='zh-CN'
      messages={zhCN}
      timeZone='Asia/Shanghai'
    >
      <QueryClientProvider client={queryClient}>
        <CertificateApplyDialog open onOpenChange={vi.fn()} />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

async function selectAccount(name: string) {
  const account = screen.getByRole('combobox', { name: 'DNS 服务商账号' });
  await waitFor(() => expect(account).toBeEnabled());
  fireEvent.keyDown(account, { key: 'ArrowDown' });
  fireEvent.click(screen.getByRole('option', { name }));
}

beforeEach(() => {
  vi.restoreAllMocks();
  HTMLElement.prototype.scrollIntoView ??= vi.fn();
  const account: DnsAccountItem = {
    id: 1,
    name: 'Cloudflare',
    type: 'cloudflare',
    scopes: [{ id: 'old', name: 'saved.example.net' }],
    verification_status: 'ready',
    last_checked_at: null,
    created_at: '',
    updated_at: '',
  };
  vi.spyOn(DnsAccountService, 'list').mockResolvedValue([
    account,
    { ...account, id: 2, name: 'AliDNS', type: 'alidns' },
  ]);
  vi.spyOn(TlsCertificateService, 'getDefaultAcmeAccount').mockResolvedValue({
    id: 3,
    email: '',
    url: '',
    created_at: '',
    updated_at: '',
  });
  vi.spyOn(TlsCertificateService, 'apply').mockRejectedValue(
    new Error('test submission'),
  );
});

it('submits the live zone and its wildcard under the newly selected DNS account', async () => {
  const listDomains = vi
    .spyOn(DnsAccountService, 'listDomains')
    .mockImplementation(async (accountId) =>
      accountId === 1 ? ['example.net'] : ['example.org', 'other.example.org'],
    );
  const user = userEvent.setup();
  renderApplication();
  const submit = screen.getByRole('button', { name: '申请通配符证书' });
  expect(submit).toBeDisabled();
  expect(listDomains).not.toHaveBeenCalled();

  await selectAccount('Cloudflare (cloudflare)');
  await user.click(
    await screen.findByRole('button', { name: '域名 选择域名' }),
  );
  await user.click(await screen.findByRole('option', { name: 'example.net' }));
  expect(screen.getByText('*.example.net')).toBeVisible();
  expect(submit).toBeEnabled();

  await selectAccount('AliDNS (alidns)');
  expect(submit).toBeDisabled();
  await user.click(
    await screen.findByRole('button', { name: '域名 选择域名' }),
  );
  const search = screen.getByRole('combobox', { name: '搜索域名' });
  await user.type(search, 'example.org');
  expect(screen.queryByRole('option', { name: 'example.net' })).toBeNull();
  expect(listDomains).toHaveBeenLastCalledWith(2, expect.any(AbortSignal));
  await user.click(screen.getByRole('option', { name: 'example.org' }));
  expect(screen.getByText('*.example.org')).toBeVisible();
  await user.click(submit);
  await waitFor(() =>
    expect(TlsCertificateService.apply).toHaveBeenCalledWith(
      expect.objectContaining({
        dns_account_id: 2,
        acme_account_id: 3,
        name: 'example.org',
        primary_domain: 'example.org',
        other_domains: '*.example.org',
      }),
    ),
  );
});

it('retries a failed lookup and preserves manual domains while switching modes', async () => {
  const listDomains = vi
    .spyOn(DnsAccountService, 'listDomains')
    .mockRejectedValueOnce(new Error('provider unavailable'))
    .mockResolvedValue([]);
  const user = userEvent.setup();
  renderApplication();
  await selectAccount('Cloudflare (cloudflare)');
  expect(await screen.findByText(/无法从 DNS 服务商获取域名/)).toBeVisible();
  await user.click(screen.getByRole('button', { name: '重试' }));
  expect(await screen.findByText(/该账号未返回可选域名/)).toBeVisible();
  expect(listDomains).toHaveBeenCalledTimes(2);

  await user.click(screen.getByRole('button', { name: '手动输入域名' }));
  await user.type(screen.getByLabelText('主域名'), 'manual.example.net');
  await user.type(screen.getByLabelText('其他域名'), 'alt.example.net');
  await user.click(screen.getByRole('button', { name: '从 DNS 账号选择' }));
  await user.click(screen.getByRole('button', { name: '手动输入域名' }));
  expect(screen.getByLabelText('主域名')).toHaveValue('manual.example.net');
  expect(screen.getByLabelText('其他域名')).toHaveValue('alt.example.net');
  await user.click(screen.getByRole('button', { name: '开始申请' }));
  await waitFor(() =>
    expect(TlsCertificateService.apply).toHaveBeenCalledWith(
      expect.objectContaining({
        dns_account_id: 1,
        name: 'manual.example.net',
        primary_domain: 'manual.example.net',
        other_domains: 'alt.example.net',
      }),
    ),
  );
});
