import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { toast } from 'sonner';
import { afterEach, expect, it, vi } from 'vitest';

import { buildPayloadFromRoute } from '@/app/(main)/proxy-routes/components/helpers';
import { AuthSection } from '@/app/(main)/proxy-routes/detail/components/auth-section';
import { services } from '@/lib/services';
import type { AuthSource } from '@/lib/services/admin/types';
import {
  type ProxyRouteItem,
  ProxyRouteService,
} from '@/lib/services/openflare';
import zhCN from '@/messages/zh-CN.json';

const source: AuthSource = {
  id: '7',
  name: 'staff',
  display_name: 'Staff SSO',
  type: 'oidc',
  is_active: true,
  icon_url: '',
  client_id: 'staff-app',
  client_secret_configured: true,
  openid_discovery_url:
    'https://sso.example.org/.well-known/openid-configuration',
  scopes: 'openid profile email',
  created_at: '2027-01-01T00:00:00Z',
  updated_at: '2027-01-01T00:00:00Z',
};
const oidc = {
  site_auth_ttl_hours: 48,
  site_oidc: {
    source_id: 7,
    subjects: ['User-1'],
    emails: ['user@example.org'],
  },
};

function renderAuth(
  overrides: Partial<ProxyRouteItem> = {},
  sources = [source],
) {
  const route = {
    id: 42,
    origin_url: 'https://origin.example.org',
    enable_https: true,
    basic_auth_enabled: false,
    basic_auth_username: '',
    basic_auth_password: '',
    ...overrides,
  } as ProxyRouteItem;
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  vi.spyOn(services.adminAuthSource, 'listAuthSources').mockResolvedValue(
    sources,
  );
  const update = vi.spyOn(ProxyRouteService, 'update').mockResolvedValue(route);
  const error = vi.spyOn(toast, 'error').mockReturnValue('error');
  vi.spyOn(toast, 'success').mockReturnValue('success');
  render(
    <NextIntlClientProvider
      locale='zh-CN'
      messages={zhCN}
      timeZone='Asia/Shanghai'
    >
      <QueryClientProvider client={client}>
        <AuthSection route={route} onRouteUpdate={vi.fn()} />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
  return { route, update, error };
}

async function choose(control: string, value: string) {
  const trigger = screen.getByTestId(control);
  await waitFor(() => expect(trigger).toBeEnabled());
  fireEvent.keyDown(trigger, { key: 'ArrowDown' });
  fireEvent.click(await screen.findByTestId(`${control}-${value}`));
}

function fill(id: string, value: string) {
  fireEvent.change(screen.getByTestId(id), { target: { value } });
}

function submit() {
  fireEvent.submit(screen.getByTestId('route-auth-form'));
}

afterEach(() => {
  vi.restoreAllMocks();
});

it('replaces password credentials with a single enabled provider and trimmed OIDC lists', async () => {
  const { update } = renderAuth(
    {
      basic_auth_enabled: true,
      basic_auth_username: 'old',
      basic_auth_password: 'secret',
    },
    [{ ...source, id: '6', is_active: false }, source],
  );
  await choose('route-auth-mode', 'oidc');
  expect(screen.queryByTestId('route-auth-password')).not.toBeInTheDocument();
  submit();
  const provider = screen.getByTestId('route-oidc-source');
  await waitFor(() => expect(provider).toHaveAttribute('aria-invalid', 'true'));
  expect(update).not.toHaveBeenCalled();
  await waitFor(() => expect(provider).toBeEnabled());
  fireEvent.keyDown(provider, { key: 'ArrowDown' });
  expect(screen.queryByTestId('route-oidc-source-6')).not.toBeInTheDocument();
  fireEvent.click(await screen.findByTestId('route-oidc-source-7'));
  fill('route-oidc-subjects', '  Person A  \n\n Person B ');
  fill('route-oidc-emails', '\n visitor@example.org \n');
  submit();
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        basic_auth_enabled: false,
        basic_auth_username: '',
        basic_auth_password: '',
        site_auth_ttl_hours: 24,
        site_oidc: {
          source_id: 7,
          subjects: ['Person A', 'Person B'],
          emails: ['visitor@example.org'],
        },
      }),
    ),
  );
});

it('requires explicit scope confirmation to allow all users and keeps unrelated edits free of auth fields', async () => {
  const { route, update } = renderAuth(oidc);
  const unrelated = buildPayloadFromRoute(route, { enabled: false });
  expect(unrelated).not.toHaveProperty('site_oidc');
  expect(unrelated).not.toHaveProperty('basic_auth_enabled');
  expect(unrelated).not.toHaveProperty('basic_auth_username');
  expect(unrelated).not.toHaveProperty('basic_auth_password');
  expect(unrelated).not.toHaveProperty('site_auth_ttl_hours');
  await waitFor(() =>
    expect(screen.getByTestId('route-oidc-source')).toHaveTextContent(
      source.display_name,
    ),
  );
  expect(screen.getByTestId('route-oidc-subjects')).toHaveValue('User-1');
  expect(screen.getByTestId('route-oidc-emails')).toHaveValue(
    'user@example.org',
  );
  // Clearing both lists while in restricted scope must block save rather than silently allowing everyone.
  fill('route-oidc-subjects', '  \n');
  fill('route-oidc-emails', '');
  submit();
  await waitFor(() =>
    expect(screen.getByTestId('route-oidc-scope')).toHaveAttribute(
      'aria-invalid',
      'true',
    ),
  );
  expect(update).not.toHaveBeenCalled();
  // Switching scope explicitly to "all" submits empty arrays.
  await choose('route-oidc-scope', 'all');
  expect(screen.queryByTestId('route-oidc-subjects')).not.toBeInTheDocument();
  submit();
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        site_auth_ttl_hours: 48,
        site_oidc: { source_id: 7, subjects: [], emails: [] },
      }),
    ),
  );
});

it('requires explicit confirmation before reusing an allowlist across OIDC providers', async () => {
  const secondSource: AuthSource = {
    ...source,
    id: '8',
    name: 'partner',
    display_name: 'Partner SSO',
  };
  const { update } = renderAuth(oidc, [source, secondSource]);
  await waitFor(() =>
    expect(screen.getByTestId('route-oidc-source')).toHaveTextContent(
      source.display_name,
    ),
  );
  await choose('route-oidc-source', '8');
  const confirmCheckbox = await screen.findByTestId(
    'route-oidc-confirm-switch',
  );
  submit();
  await waitFor(() =>
    expect(confirmCheckbox).toHaveAttribute('aria-invalid', 'true'),
  );
  expect(update).not.toHaveBeenCalled();
  fireEvent.click(confirmCheckbox);
  submit();
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        site_oidc: {
          source_id: 8,
          subjects: ['User-1'],
          emails: ['user@example.org'],
        },
      }),
    ),
  );
});

it.each(['none', 'basic', 'site'])(
  'does not silently replace a missing source, and clears OIDC when switching to %s',
  async (mode) => {
    const { error, update } = renderAuth(oidc, [{ ...source, id: '9' }]);
    await waitFor(() =>
      expect(screen.getByTestId('route-oidc-source')).toBeEnabled(),
    );
    expect(screen.getByTestId('route-oidc-unavailable')).toHaveTextContent(
      '#7',
    );
    submit();
    await waitFor(() => expect(error).toHaveBeenCalled());
    expect(update).not.toHaveBeenCalled();
    await choose('route-auth-mode', mode);
    if (mode !== 'none') {
      fill('route-auth-username', 'visitor');
      fill('route-auth-password', 'secret');
    }
    submit();
    await waitFor(() =>
      expect(update).toHaveBeenCalledWith(
        42,
        expect.objectContaining({
          basic_auth_enabled: mode === 'basic',
          site_auth_ttl_hours: mode === 'site' ? 48 : 0,
          site_oidc: { source_id: 0, subjects: [], emails: [] },
        }),
      ),
    );
  },
);

it('requires HTTPS and a session duration from 1 to 720 hours', async () => {
  const { update } = renderAuth({ ...oidc, enable_https: false });
  await waitFor(() =>
    expect(screen.getByTestId('route-oidc-source')).toBeEnabled(),
  );
  fill('route-auth-ttl', '721');
  submit();
  await waitFor(() =>
    expect(screen.getByTestId('route-auth-mode')).toHaveAttribute(
      'aria-invalid',
      'true',
    ),
  );
  expect(screen.getByTestId('route-auth-ttl')).toHaveAttribute(
    'aria-invalid',
    'true',
  );
  expect(update).not.toHaveBeenCalled();
});

it('rejects 101 entries in either list without truncating input and accepts 100', async () => {
  const { update } = renderAuth(oidc);
  await waitFor(() =>
    expect(screen.getByTestId('route-oidc-source')).toBeEnabled(),
  );
  const lines = Array.from({ length: 101 }, (_, n) => `user${n}@example.org`);
  for (const field of ['subjects', 'emails']) {
    fill(`route-oidc-${field}`, lines.join('\n'));
  }
  submit();
  for (const field of ['subjects', 'emails']) {
    const control = screen.getByTestId(`route-oidc-${field}`);
    await waitFor(() =>
      expect(control).toHaveAttribute('aria-invalid', 'true'),
    );
    expect(control).toHaveValue(lines.join('\n'));
  }
  expect(update).not.toHaveBeenCalled();
  const valid = lines.slice(0, 100);
  fill('route-oidc-subjects', valid.join('\n'));
  fill('route-oidc-emails', valid.join('\n'));
  fill('route-auth-ttl', '720');
  submit();
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        site_auth_ttl_hours: 720,
        site_oidc: { source_id: 7, subjects: valid, emails: valid },
      }),
    ),
  );
});
