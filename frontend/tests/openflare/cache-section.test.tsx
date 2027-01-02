import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { CacheSection } from '@/app/(main)/proxy-routes/detail/components/cache-section';
import { proxyRouteFormIds } from '@/app/(main)/proxy-routes/detail/helpers';
import {
  ProxyRouteService,
  type ProxyRouteItem,
} from '@/lib/services/openflare';
import messages from '@/messages/zh-CN.json';

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

function makeRoute(overrides: Partial<ProxyRouteItem> = {}): ProxyRouteItem {
  return {
    id: 12,
    site_name: 'demo-site',
    zone_domain_ids: [1],
    zone_domains: [
      { id: 1, zone_id: 1, domain: 'demo.example.com', cert_id: null },
    ],
    origin_id: null,
    origin_url: 'http://127.0.0.1:8080',
    origin_host: '',
    upstreams: '["http://127.0.0.1:8080"]',
    upstream_list: ['http://127.0.0.1:8080'],
    enabled: true,
    enable_https: false,
    enable_http2: true,
    redirect_http: false,
    limit_conn_per_server: 0,
    limit_conn_per_ip: 0,
    limit_rate: '',
    limit_req_per_ip: '',
    cache_enabled: true,
    cache_policy: 'static',
    cache_rules: '[]',
    cache_rule_list: [],
    cache_share_scope: 'origin_explicit',
    cache_public_paths: '[]',
    cache_public_path_list: [],
    cache_exclude_paths: '[]',
    cache_exclude_path_list: [],
    custom_headers: '[]',
    custom_header_list: [],
    basic_auth_enabled: false,
    basic_auth_username: '',
    basic_auth_password: '',
    upstream_type: 'direct',
    created_at: '2026-12-30T00:00:00Z',
    updated_at: '2026-12-30T00:00:00Z',
    ...overrides,
  };
}

function renderSection(route: ProxyRouteItem, onRouteUpdate = vi.fn()) {
  return render(
    <NextIntlClientProvider locale='zh-CN' messages={messages}>
      <CacheSection route={route} onRouteUpdate={onRouteUpdate} />
    </NextIntlClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('CacheSection share scope and path lists', () => {
  it('requires at least one valid public path for public_paths and saves scope and exclusions', async () => {
    const user = userEvent.setup();
    const updated = makeRoute({
      cache_share_scope: 'public_paths',
      cache_public_path_list: ['/assets/'],
      cache_exclude_path_list: ['/private/'],
    });
    const updateSpy = vi
      .spyOn(ProxyRouteService, 'update')
      .mockResolvedValue(updated);
    const onRouteUpdate = vi.fn();

    renderSection(makeRoute(), onRouteUpdate);

    // Switch to public_paths preset and try saving without paths -> validation error.
    await user.click(screen.getByTestId('cache-preset-public_dirs'));
    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    expect(await screen.findByTestId('cache-public-path-error')).toBeVisible();
    expect(updateSpy).not.toHaveBeenCalled();

    // Reject traversal segment before adding.
    await user.type(
      screen.getByTestId('cache-public-path-input'),
      '/assets/../secret',
    );
    await user.click(screen.getByTestId('cache-public-path-add'));
    expect(screen.getByTestId('cache-public-path-error')).toHaveTextContent(
      messages.proxyRoutes.validation.invalidCachePathTraversal.replace(
        '{rule}',
        '/assets/../secret',
      ),
    );

    // Add valid public directory and exclude rule (in rules tier), then save.
    await user.clear(screen.getByTestId('cache-public-path-input'));
    await user.type(screen.getByTestId('cache-public-path-input'), '/assets/');
    await user.click(screen.getByTestId('cache-public-path-add'));
    expect(screen.getByTestId('cache-public-path-chip-0')).toHaveTextContent(
      '/assets/',
    );

    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.type(
      screen.getByTestId('cache-exclude-path-input'),
      '/private/',
    );
    await user.click(screen.getByTestId('cache-exclude-path-add'));
    expect(screen.getByTestId('cache-exclude-path-chip-0')).toHaveTextContent(
      '/private/',
    );

    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    await waitFor(() => expect(updateSpy).toHaveBeenCalledTimes(1));
    expect(updateSpy.mock.calls[0]?.[1]).toMatchObject({
      cache_enabled: true,
      cache_policy: 'static',
      cache_share_scope: 'public_paths',
      cache_public_paths: ['/assets/'],
      cache_exclude_paths: ['/private/'],
    });
    expect(onRouteUpdate).toHaveBeenCalledWith(updated);
  });

  it('shows protected notice for edge_protected and toggles collapsible tiers', async () => {
    const user = userEvent.setup();
    renderSection(makeRoute());

    expect(screen.queryByTestId('cache-rules-badge')).toBeNull();
    expect(screen.queryByTestId('cache-expert-badge')).toBeNull();
    expect(screen.queryByTestId('cache-purge-host')).toBeNull();
    expect(screen.queryByTestId('cache-policy-select')).toBeNull();

    await user.click(screen.getByTestId('cache-rules-toggle'));
    expect(screen.queryByTestId('cache-policy-select')).toBeNull();

    await user.click(screen.getByTestId('cache-advanced-toggle'));
    expect(screen.queryByTestId('cache-protected-notice')).toBeNull();
    await user.click(screen.getByTestId('cache-share-scope-edge_protected'));
    expect(screen.getByTestId('cache-protected-notice')).toBeVisible();
    expect(screen.getByTestId('cache-expert-badge')).toBeVisible();
    expect(screen.getByTestId('cache-purge-host')).toBeVisible();

    await user.click(screen.getByTestId('cache-policy-select'));
    const options = await screen.findAllByRole('option');
    await user.click(options[2]!);
    expect(screen.getByTestId('cache-rules-textarea')).toBeVisible();
  });

  it('auto-expands tiers when non-default rules or security options are active', () => {
    renderSection(
      makeRoute({
        cache_exclude_path_list: ['/private/'],
        cache_share_scope: 'edge_protected',
      }),
    );
    expect(screen.getByTestId('cache-exclude-path-input')).toBeVisible();
    expect(screen.getByTestId('cache-protected-notice')).toBeVisible();
    expect(screen.getByTestId('cache-rules-badge')).toBeVisible();
    expect(screen.getByTestId('cache-expert-badge')).toBeVisible();
    expect(screen.getByTestId('cache-purge-host')).toBeVisible();
  });

  it('commits valid draft path on blur and keeps invalid draft with error', async () => {
    const user = userEvent.setup();
    renderSection(makeRoute());

    await user.click(screen.getByTestId('cache-rules-toggle'));
    const input = screen.getByTestId('cache-exclude-path-input');
    await user.type(input, '/private/');
    await user.tab();
    expect(screen.getByTestId('cache-exclude-path-chip-0')).toHaveTextContent(
      '/private/',
    );
    expect(input).toHaveValue('');

    await user.type(input, 'relative/bad');
    await user.tab();
    expect(screen.getByTestId('cache-exclude-path-error')).toBeVisible();
    expect(input).toHaveValue('relative/bad');
  });

  it('supports prefix purge and full-site purge confirmation dialog', async () => {
    const user = userEvent.setup();
    const purgeSpy = vi
      .spyOn(ProxyRouteService, 'purgeCache')
      .mockResolvedValue({
        route_id: 12,
        mode: 'prefix',
        target: '/assets/',
        request_id: 'req-1',
      });
    renderSection(makeRoute({ cache_enabled: true }));

    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-purge-host'));
    await user.click((await screen.findAllByRole('option'))[1]!);
    await user.type(screen.getByTestId('cache-purge-target'), '/assets/');
    await user.click(screen.getByTestId('cache-purge-submit'));
    await waitFor(() =>
      expect(purgeSpy).toHaveBeenCalledWith(12, {
        mode: 'prefix',
        host: 'demo.example.com',
        target: '/assets/',
      }),
    );

    await user.click(screen.getByTestId('cache-purge-host'));
    await user.click((await screen.findAllByRole('option'))[0]!);
    await user.click(screen.getByTestId('cache-purge-mode'));
    const options = await screen.findAllByRole('option');
    await user.click(options[2]!);
    await user.click(screen.getByTestId('cache-purge-submit'));

    const dialog = await screen.findByRole('alertdialog');
    const buttons = dialog.querySelectorAll('button');
    await user.click(buttons[buttons.length - 1]!);
    await waitFor(() =>
      expect(purgeSpy).toHaveBeenCalledWith(12, {
        mode: 'site',
        target: undefined,
      }),
    );
  });

  it('validates wildcard purge subdomain input and trims trailing dot', async () => {
    const user = userEvent.setup();
    const purgeSpy = vi
      .spyOn(ProxyRouteService, 'purgeCache')
      .mockResolvedValue({
        route_id: 12,
        host: 'cdn.static.example.com',
        mode: 'prefix',
        target: '/assets/',
        request_id: 'req-2',
      });
    renderSection(
      makeRoute({
        cache_enabled: true,
        zone_domains: [
          {
            id: 1,
            zone_id: 1,
            domain: '*.static.example.com',
            cert_id: null,
          },
        ],
      }),
    );

    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-purge-host'));
    await user.click((await screen.findAllByRole('option'))[1]!);
    await user.type(screen.getByTestId('cache-purge-target'), '/assets/');
    await user.type(
      screen.getByTestId('cache-purge-subdomain'),
      'a.b.static.example.com',
    );
    await user.click(screen.getByTestId('cache-purge-submit'));
    expect(await screen.findByTestId('cache-purge-error')).toBeVisible();
    expect(purgeSpy).not.toHaveBeenCalled();

    await user.clear(screen.getByTestId('cache-purge-subdomain'));
    await user.type(
      screen.getByTestId('cache-purge-subdomain'),
      'CDN.static.example.com.',
    );
    await user.click(screen.getByTestId('cache-purge-submit'));
    await waitFor(() =>
      expect(purgeSpy).toHaveBeenCalledWith(12, {
        mode: 'prefix',
        host: 'cdn.static.example.com',
        target: '/assets/',
      }),
    );
  });

  it('blocks save on invalid draft and supports purge validation while disabled', async () => {
    const user = userEvent.setup();
    const updateSpy = vi.spyOn(ProxyRouteService, 'update');
    renderSection(makeRoute({ cache_enabled: false }));

    expect(screen.getByTestId('cache-purge-submit')).toBeVisible();
    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-purge-mode'));
    const options = await screen.findAllByRole('option');
    await user.click(options[1]!);
    await user.type(
      screen.getByTestId('cache-purge-target'),
      '/assets/app.js#top',
    );
    await user.click(screen.getByTestId('cache-purge-submit'));
    expect(await screen.findByTestId('cache-purge-error')).toBeVisible();

    await user.click(screen.getByTestId('cache-enabled-switch'));
    await user.type(screen.getByTestId('cache-exclude-path-input'), 'bad/path');
    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    expect(await screen.findByTestId('cache-exclude-path-error')).toBeVisible();
    expect(updateSpy).not.toHaveBeenCalled();
  });

  it('configures flexible cache key and edge signed URL with generated secret', async () => {
    const user = userEvent.setup();
    const updated = makeRoute({
      cache_enabled: true,
      cache_advanced: {
        cache_key: {
          query_mode: 'ignore_list',
          query_params: ['utm_*', 'fbclid', 'gclid'],
          extra_vary_headers: ['x-device-class'],
        },
        signed_url: {
          enabled: true,
          has_secret: true,
          paths: ['/downloads/'],
          sign_param: 'sign',
          expires_param: 'expires',
          bind_client_ip: true,
          clock_skew_sec: 0,
        },
      },
    });
    const updateSpy = vi
      .spyOn(ProxyRouteService, 'update')
      .mockResolvedValue(updated);
    renderSection(makeRoute({ cache_enabled: true }));

    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-query-mode'));
    const queryOptions = await screen.findAllByRole('option');
    await user.click(queryOptions[2]!);
    await user.click(screen.getByTestId('cache-query-param-preset'));
    expect(screen.getByTestId('cache-query-param-chip-0')).toHaveTextContent(
      'utm_*',
    );

    await user.click(screen.getByTestId('cache-advanced-toggle'));
    await user.type(
      screen.getByTestId('cache-extra-vary-input'),
      'X-Device-Class',
    );
    await user.click(screen.getByTestId('cache-extra-vary-add'));
    expect(screen.getByTestId('cache-extra-vary-chip-0')).toHaveTextContent(
      'x-device-class',
    );

    await user.click(screen.getByTestId('cache-signed-url-enabled'));
    await user.click(screen.getByTestId('cache-signed-url-generate'));
    const secretVal = (
      screen.getByTestId('cache-signed-url-secret') as HTMLInputElement
    ).value;
    expect(secretVal).toHaveLength(64);
    await user.type(
      screen.getByTestId('cache-signed-url-path-input'),
      '/downloads/',
    );
    await user.click(screen.getByTestId('cache-signed-url-path-add'));
    await user.click(screen.getByTestId('cache-signed-url-bind-ip'));

    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    await waitFor(() => expect(updateSpy).toHaveBeenCalledTimes(1));
    expect(updateSpy.mock.calls[0]?.[1]?.cache_advanced).toMatchObject({
      cache_key: {
        query_mode: 'ignore_list',
        query_params: ['utm_*', 'fbclid', 'gclid'],
        extra_vary_headers: ['x-device-class'],
      },
      signed_url: {
        enabled: true,
        secret: secretVal,
        paths: ['/downloads/'],
        sign_param: 'sign',
        expires_param: 'expires',
        bind_client_ip: true,
      },
    });
  });

  it('clears draft error on unmount and omits cache_key when cache is disabled', async () => {
    const user = userEvent.setup();
    const updateSpy = vi
      .spyOn(ProxyRouteService, 'update')
      .mockResolvedValue(makeRoute({ cache_enabled: false }));
    renderSection(
      makeRoute({
        cache_enabled: true,
        cache_share_scope: 'public_paths',
        cache_public_path_list: ['/assets/'],
      }),
    );

    const publicInput = screen.getByTestId('cache-public-path-input');
    await user.type(publicInput, 'invalid-path');
    await user.tab();
    expect(await screen.findByTestId('cache-public-path-error')).toBeVisible();

    // Switching preset unmounts public_paths PathListField; its error must clear.
    await user.click(screen.getByTestId('cache-preset-safe_static'));
    await user.click(screen.getByTestId('cache-enabled-switch'));
    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    await waitFor(() => expect(updateSpy).toHaveBeenCalledTimes(1));
    expect(updateSpy.mock.calls[0]?.[1]?.cache_enabled).toBe(false);
    expect(
      updateSpy.mock.calls[0]?.[1]?.cache_advanced?.cache_key,
    ).toBeUndefined();
  });

  it('validates advanced cache key and signed URL settings before calling the API', async () => {
    const user = userEvent.setup();
    const updateSpy = vi
      .spyOn(ProxyRouteService, 'update')
      .mockResolvedValue(makeRoute({ cache_enabled: true }));
    renderSection(makeRoute({ cache_enabled: true }));

    const saveButton = screen.getByTestId(
      `section-save-${proxyRouteFormIds.cache}`,
    );
    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-query-mode'));
    await user.click((await screen.findAllByRole('option'))[2]!);
    await user.click(saveButton);
    expect(await screen.findByTestId('cache-advanced-error')).toHaveTextContent(
      '至少需要一条查询参数规则',
    );
    expect(updateSpy).not.toHaveBeenCalled();

    await user.click(screen.getByTestId('cache-query-param-preset'));
    await user.click(screen.getByTestId('cache-advanced-toggle'));
    await user.click(screen.getByTestId('cache-signed-url-enabled'));
    await user.click(saveButton);
    expect(await screen.findByTestId('cache-advanced-error')).toHaveTextContent(
      '请填写或生成签名密钥',
    );
    expect(updateSpy).not.toHaveBeenCalled();

    const secretInput = screen.getByTestId('cache-signed-url-secret');
    await user.type(secretInput, 'too-short');
    await user.click(saveButton);
    expect(await screen.findByTestId('cache-advanced-error')).toHaveTextContent(
      '16–256 字节',
    );
    expect(updateSpy).not.toHaveBeenCalled();

    await user.clear(secretInput);
    await user.type(secretInput, '0123456789abcdef0123456789abcdef');
    await user.clear(screen.getByTestId('cache-signed-url-expires-param'));
    await user.type(
      screen.getByTestId('cache-signed-url-expires-param'),
      'sign',
    );
    await user.click(saveButton);
    expect(await screen.findByTestId('cache-advanced-error')).toHaveTextContent(
      '不能相同',
    );
    expect(updateSpy).not.toHaveBeenCalled();

    await user.clear(screen.getByTestId('cache-signed-url-expires-param'));
    await user.type(
      screen.getByTestId('cache-signed-url-expires-param'),
      'expires',
    );
    await user.click(saveButton);
    await waitFor(() => expect(updateSpy).toHaveBeenCalledTimes(1));
    expect(
      screen.queryByTestId('cache-advanced-error'),
    ).not.toBeInTheDocument();
  });

  it('supports simple purge controls in the default collapsed view', async () => {
    const user = userEvent.setup();
    const purgeSpy = vi
      .spyOn(ProxyRouteService, 'purgeCache')
      .mockResolvedValue({
        route_id: 12,
        mode: 'prefix',
        target: '/static/',
        request_id: 'req-simple',
      });
    renderSection(makeRoute({ cache_enabled: true }));

    expect(screen.queryByTestId('cache-purge-host')).toBeNull();
    await user.type(screen.getByTestId('cache-purge-target'), '/static/');
    await user.click(screen.getByTestId('cache-purge-submit'));
    await waitFor(() =>
      expect(purgeSpy).toHaveBeenCalledWith(12, {
        mode: 'prefix',
        target: '/static/',
      }),
    );

    await user.click(screen.getByTestId('cache-purge-all'));
    const dialog = await screen.findByRole('alertdialog');
    const buttons = dialog.querySelectorAll('button');
    await user.click(buttons[buttons.length - 1]!);
    await waitFor(() =>
      expect(purgeSpy).toHaveBeenCalledWith(12, {
        mode: 'site',
        target: undefined,
      }),
    );
  });

  it('auto-expands collapsed section when submitting an invalid setting inside it', async () => {
    const user = userEvent.setup();
    const updateSpy = vi.spyOn(ProxyRouteService, 'update');
    renderSection(makeRoute({ cache_enabled: true }));

    await user.click(screen.getByTestId('cache-rules-toggle'));
    await user.click(screen.getByTestId('cache-query-mode'));
    await user.click((await screen.findAllByRole('option'))[2]!);
    // Collapse the section again and submit -> should auto-reopen with error.
    await user.click(screen.getByTestId('cache-rules-toggle'));
    expect(screen.queryByTestId('cache-query-mode')).toBeNull();

    await user.click(
      screen.getByTestId(`section-save-${proxyRouteFormIds.cache}`),
    );
    expect(await screen.findByTestId('cache-advanced-error')).toBeVisible();
    expect(screen.getByTestId('cache-query-mode')).toBeVisible();
    expect(updateSpy).not.toHaveBeenCalled();
  });

  it('switches directly from public_dirs preset to custom preset', async () => {
    const user = userEvent.setup();
    renderSection(makeRoute({ cache_enabled: true }));

    await user.click(screen.getByTestId('cache-preset-public_dirs'));
    expect(screen.getByTestId('cache-preset-public_dirs')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(screen.getByTestId('cache-public-path-input')).toBeVisible();
    expect(screen.queryByTestId('cache-custom-policy-box')).toBeNull();

    await user.click(screen.getByTestId('cache-preset-custom'));
    expect(screen.getByTestId('cache-preset-custom')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(screen.getByTestId('cache-preset-public_dirs')).toHaveAttribute(
      'aria-checked',
      'false',
    );
    expect(screen.getByTestId('cache-custom-policy-box')).toBeVisible();
    expect(screen.getByTestId('cache-public-path-input')).toBeVisible();
  });
});
