import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { describe, expect, it, vi } from 'vitest';

import { CertificateConsole } from '@/app/(main)/certificates/certificate-console';
import { TooltipProvider } from '@/components/ui/tooltip';
import {
  TlsCertificateService,
  type TlsCertificateListItem,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

const now = Date.parse('2027-01-02T09:00:00Z');
const day = 86_400_000;

function makeCert(
  id: number,
  name: string,
  afterDays: number,
  patch: Partial<TlsCertificateListItem> = {},
): TlsCertificateListItem {
  return {
    id,
    name,
    provider: 'acme',
    acme_account_id: 0,
    dns_account_id: 0,
    key_algorithm: 'EC256',
    auto_renew: true,
    primary_domain: name,
    other_domains: '',
    dns_names: [name, `*.${name}`],
    disable_cname: false,
    skip_dns: false,
    dns1: '',
    dns2: '',
    apply_status: 'ready',
    apply_message: '',
    not_before: new Date(now - 30 * day).toISOString(),
    not_after: new Date(now + afterDays * day).toISOString(),
    remark: '',
    created_at: '',
    updated_at: '',
    ...patch,
  };
}

function renderConsole(certificates: TlsCertificateListItem[]) {
  vi.spyOn(TlsCertificateService, 'getById').mockImplementation(async (id) => ({
    ...certificates.find((c) => c.id === id)!,
    linked_domains: 0,
    cert_pem: undefined,
    key_pem: undefined,
  }));
  const onToggleAutoRenew = vi.fn();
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
        <TooltipProvider>
          <CertificateConsole
            asOf={now}
            certificates={certificates}
            onApply={vi.fn()}
            onImport={vi.fn()}
            onView={vi.fn()}
            onEdit={vi.fn()}
            onRenew={vi.fn()}
            onToggleAutoRenew={onToggleAutoRenew}
            onDelete={vi.fn()}
          />
        </TooltipProvider>
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
  return { onToggleAutoRenew };
}

describe('CertificateConsole master-detail interactions', () => {
  it('filters by status tab including failed and expired under issues', async () => {
    const user = userEvent.setup();
    renderConsole([
      makeCert(1, 'valid.example', 60),
      makeCert(2, 'soon.example', 10),
      makeCert(3, 'expired.example', -2),
      makeCert(4, 'failed.example', 45, {
        apply_status: 'error',
        apply_message: 'DNS timeout',
      }),
    ]);

    expect(screen.getByTestId('cert-row-1')).toBeVisible();
    expect(screen.getByTestId('cert-row-2')).toBeVisible();
    expect(screen.getByTestId('cert-row-3')).toBeVisible();
    expect(screen.getByTestId('cert-row-4')).toBeVisible();

    await user.click(screen.getByTestId('cert-tab-issues'));
    expect(screen.getByTestId('cert-row-3')).toBeVisible();
    expect(screen.getByTestId('cert-row-4')).toBeVisible();
    expect(screen.queryByTestId('cert-row-1')).toBeNull();
    expect(screen.queryByTestId('cert-row-2')).toBeNull();
  });

  it('closes and reopens the detail panel and toggles auto-renew without switching selection', async () => {
    const user = userEvent.setup();
    const { onToggleAutoRenew } = renderConsole([
      makeCert(1, 'first.example', 20),
      makeCert(2, 'second.example', 60, { auto_renew: true }),
    ]);

    expect(screen.getByTestId('cert-detail-panel')).toBeVisible();
    await user.click(screen.getByTestId('cert-detail-close'));
    expect(screen.queryByTestId('cert-detail-panel')).toBeNull();

    const row2 = screen.getByTestId('cert-row-2');
    await user.click(within(row2).getByRole('switch'));
    expect(onToggleAutoRenew).toHaveBeenCalledWith(
      expect.objectContaining({ id: 2, name: 'second.example' }),
      false,
    );
    expect(screen.queryByTestId('cert-detail-panel')).toBeNull();

    await user.click(row2);
    expect(screen.getByTestId('cert-detail-panel')).toBeVisible();
    expect(
      within(screen.getByTestId('cert-detail-panel')).getByRole('heading', {
        level: 3,
      }),
    ).toHaveTextContent('second.example');
  });
});
