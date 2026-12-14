import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SmartDNSDeploymentCommands } from '@/app/(main)/dns/smartdns/deployment-commands';
import { InstallCommand } from '@/app/(main)/nodes/components/install-command';
import { DeployCommandDialog } from '@/app/(main)/tunnels/components/deploy-command-dialog';
import { Sensitive, SensitiveVisibilityToggle } from '@/components/common';
import { TooltipProvider } from '@/components/ui/tooltip';
import {
  SENSITIVE_VISIBILITY_STORAGE_KEY,
  SensitiveVisibilityProvider,
  setSensitiveRevealed,
} from '@/contexts/sensitive-visibility-context';
import type { NodeItem } from '@/lib/services/openflare';
import en from '@/messages/en.json';

function createMemoryStorage() {
  const store = new Map<string, string>();
  return {
    get length() {
      return store.size;
    },
    clear: () => store.clear(),
    getItem: (key: string) => store.get(key) ?? null,
    key: (index: number) => Array.from(store.keys())[index] ?? null,
    removeItem: (key: string) => {
      store.delete(key);
    },
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
  } satisfies Storage;
}

function renderWithIntl(ui: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  function Wrapper({ children }: { children: React.ReactNode }) {
    return (
      <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
        <QueryClientProvider client={client}>
          <TooltipProvider>{children}</TooltipProvider>
        </QueryClientProvider>
      </NextIntlClientProvider>
    );
  }
  return render(ui, { wrapper: Wrapper });
}

describe('Global sensitive visibility store and UI components', () => {
  beforeEach(() => {
    const memoryStorage = createMemoryStorage();
    vi.stubGlobal('localStorage', memoryStorage);
    setSensitiveRevealed(false);
    document.documentElement.removeAttribute('data-sensitive-revealed');
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    document.documentElement.removeAttribute('data-sensitive-revealed');
  });

  it('defaults to blurred, persists preference in localStorage, and gates native title tooltips', () => {
    renderWithIntl(
      <SensitiveVisibilityProvider>
        <SensitiveVisibilityToggle />
        <Sensitive title='203.0.113.10'>203.0.113.10</Sensitive>
        <Sensitive fallback='Unconfigured'>{''}</Sensitive>
      </SensitiveVisibilityProvider>,
    );

    const toggle = screen.getByRole('button', {
      name: en.layout.header.toggleSensitiveVisibility,
    });
    const value = screen.getByText('203.0.113.10');
    const fallback = screen.getByText('Unconfigured');

    expect(toggle).toHaveAttribute('aria-pressed', 'false');
    expect(value).toHaveAttribute('data-sensitive-hidden', 'true');
    expect(value).toHaveClass('blur-xs', 'select-none');
    expect(value).not.toHaveAttribute('title');
    expect(fallback).not.toHaveAttribute('data-sensitive-hidden');
    expect(document.documentElement.dataset.sensitiveRevealed).toBe('false');

    fireEvent.click(toggle);

    expect(toggle).toHaveAttribute('aria-pressed', 'true');
    expect(value).toHaveAttribute('data-sensitive-hidden', 'false');
    expect(value).not.toHaveClass('blur-xs');
    expect(value).toHaveAttribute('title', '203.0.113.10');
    expect(window.localStorage.getItem(SENSITIVE_VISIBILITY_STORAGE_KEY)).toBe(
      'true',
    );
    expect(document.documentElement.dataset.sensitiveRevealed).toBe('true');

    fireEvent.click(toggle);

    expect(toggle).toHaveAttribute('aria-pressed', 'false');
    expect(value).toHaveAttribute('data-sensitive-hidden', 'true');
    expect(value).not.toHaveAttribute('title');
    expect(window.localStorage.getItem(SENSITIVE_VISIBILITY_STORAGE_KEY)).toBe(
      'false',
    );
  });

  it('recovers from malformed localStorage, survives storage errors, and syncs across tabs', () => {
    window.localStorage.setItem(SENSITIVE_VISIBILITY_STORAGE_KEY, '{invalid');

    renderWithIntl(<Sensitive>198.51.100.7</Sensitive>);
    const secret = screen.getByText('198.51.100.7');
    expect(secret).toHaveAttribute('data-sensitive-hidden', 'true');

    act(() => {
      window.localStorage.setItem(SENSITIVE_VISIBILITY_STORAGE_KEY, 'true');
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: SENSITIVE_VISIBILITY_STORAGE_KEY,
          newValue: 'true',
        }),
      );
    });
    expect(secret).toHaveAttribute('data-sensitive-hidden', 'false');

    vi.spyOn(window.localStorage, 'getItem').mockImplementation(() => {
      throw new Error('storage disabled');
    });
    vi.spyOn(window.localStorage, 'setItem').mockImplementation(() => {
      throw new Error('storage disabled');
    });

    act(() => {
      setSensitiveRevealed(false);
    });
    expect(secret).toHaveAttribute('data-sensitive-hidden', 'true');
  });

  it('supports asChild without duplicating wrapper elements', () => {
    renderWithIntl(
      <>
        <SensitiveVisibilityToggle />
        <Sensitive asChild>
          <input readOnly value='secret-token' aria-label='Token input' />
        </Sensitive>
      </>,
    );

    const input = screen.getByLabelText('Token input');
    expect(input).toHaveAttribute('data-sensitive-hidden', 'true');
    expect(input).toHaveClass('blur-xs');

    fireEvent.click(
      screen.getByRole('button', {
        name: en.layout.header.toggleSensitiveVisibility,
      }),
    );
    expect(input).toHaveAttribute('data-sensitive-hidden', 'false');
    expect(input).not.toHaveClass('blur-xs');
  });

  it('controls node install, SmartDNS deploy, and tunnel deploy secrets via global eye with no local toggles', () => {
    const node = {
      id: 1,
      node_id: 'edge-1',
      name: 'Edge 1',
      ip: '203.0.113.10',
      node_type: 'edge_node',
      access_token: 'node_secret_abc',
    } as NodeItem;

    const { rerender } = renderWithIntl(
      <>
        <SensitiveVisibilityToggle />
        <InstallCommand node={node} />
        <SmartDNSDeploymentCommands
          token='dns_secret_xyz'
          tokenType='instance'
          tokenLabel='Instance token'
          instanceId='dns-1'
        />
      </>,
    );

    expect(
      screen.queryByRole('button', { name: /show token|hide token/i }),
    ).not.toBeInTheDocument();

    const nodeToken = screen.getByText('node_secret_abc');
    const dnsInput = screen.getByDisplayValue('dns_secret_xyz');

    expect(nodeToken).toHaveAttribute('data-sensitive-hidden', 'true');
    expect(dnsInput).toHaveAttribute('data-sensitive-hidden', 'true');

    fireEvent.click(
      screen.getByRole('button', {
        name: en.layout.header.toggleSensitiveVisibility,
      }),
    );

    expect(nodeToken).toHaveAttribute('data-sensitive-hidden', 'false');
    expect(dnsInput).toHaveAttribute('data-sensitive-hidden', 'false');

    rerender(
      <>
        <SensitiveVisibilityToggle />
        <DeployCommandDialog
          open
          title='Tunnel Deploy'
          accessToken='tun_access'
          bootstrapToken='tun_boot_secret'
          serverUrl='https://panel.example.test'
          deployCommand='openflare-tunnel --token tun_boot_secret'
          onClose={vi.fn()}
        />
      </>,
    );

    const tunToken = screen.getByText('tun_boot_secret');
    expect(tunToken).toHaveAttribute('data-sensitive-hidden', 'false');

    act(() => {
      setSensitiveRevealed(false);
    });
    expect(tunToken).toHaveAttribute('data-sensitive-hidden', 'true');
  });
});
