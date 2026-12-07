import { act, render, renderHook, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  consumeRedirectTarget,
  isValidEmail,
  parseConfigBool,
  peekRedirectTarget,
  persistRedirectTarget,
  useCapChallenge,
  useCooldown,
} from '@/components/auth/auth-form-utils';
import { CapWidget } from '@/components/auth/cap-widget';
import { RequireAdminAuth, RequireAuth } from '@/components/auth/require-auth';

const mockGetCapToken = vi.fn();
vi.mock('@/lib/cap-solver', () => ({
  getCapToken: (...args: unknown[]) => mockGetCapToken(...args),
}));

const mockUseUser = vi.fn();
vi.mock('@/contexts/user-context', () => ({
  useUser: () => mockUseUser(),
}));

const mockUsePublicConfig = vi.fn();
vi.mock('@/hooks/use-public-config', () => ({
  usePublicConfig: () => mockUsePublicConfig(),
}));

const messages = {
  auth: {
    capWidget: {
      clickToStart: 'Click to verify',
      waitingVerification: 'Waiting for verification',
      verifying: 'Verifying...',
      verificationPassed: 'Verification passed',
      verificationFailed: 'Verification failed',
      retry: 'Retry',
    },
    requireAuth: {
      accessDenied: 'Access Denied',
      noPermission: 'You do not have permission to view this page.',
    },
  },
  runtime: {
    load_failed_d1d04482: 'Load failed',
    retry_b8784c8d: 'Retry',
    an_unknown_error_occurred_please_try_again_79a9f98a:
      'An unknown error occurred',
    view_error_details_9e7e4e37: 'View error details',
  },
};

function renderWithIntl(ui: ReactNode) {
  return render(
    <NextIntlClientProvider locale='en' messages={messages}>
      {ui}
    </NextIntlClientProvider>,
  );
}

describe('F07 auth utilities, guards, and CapWidget', () => {
  afterEach(() => {
    vi.clearAllMocks();
    vi.unstubAllGlobals();
    sessionStorage.clear();
  });

  it('parses config booleans, validates email format, and handles safe redirects', () => {
    expect(parseConfigBool(undefined, true)).toBe(true);
    expect(parseConfigBool('true', false)).toBe(true);
    expect(parseConfigBool('false', true)).toBe(false);

    expect(isValidEmail('user@example.com')).toBe(true);
    expect(isValidEmail('invalid-email')).toBe(false);

    persistRedirectTarget('https://evil.example/steal');
    expect(peekRedirectTarget(null)).toBe('/');

    persistRedirectTarget('/websites?tab=overview');
    expect(peekRedirectTarget(null)).toBe('/websites?tab=overview');
    expect(consumeRedirectTarget(null)).toBe('/websites?tab=overview');
    expect(consumeRedirectTarget(null)).toBe('/');
  });

  it('manages one-time Cap challenge tokens and cooldown timers', () => {
    vi.useFakeTimers();
    const { result } = renderHook(() => {
      const cap = useCapChallenge();
      const [cooldown, setCooldown] = useCooldown(2);
      return { cap, cooldown, setCooldown };
    });

    expect(result.current.cooldown).toBe(2);
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    expect(result.current.cooldown).toBe(1);
    vi.useRealTimers();

    act(() => {
      result.current.cap.handleCapToken('cap-token-1');
    });
    expect(result.current.cap.capReady).toBe(true);
    let headers: Record<string, string> | undefined;
    act(() => {
      headers = result.current.cap.consumeCapHeaders(true);
    });
    expect(headers).toEqual({
      'X-Cap-Token': 'cap-token-1',
    });
    expect(result.current.cap.capReady).toBe(false);
    expect(result.current.cap.consumeCapHeaders(true)).toBeUndefined();

    const prevKey = result.current.cap.capResetKey;
    act(() => {
      result.current.cap.resetCap(true);
    });
    expect(result.current.cap.capResetKey).toBe(prevKey + 1);
  });

  it('guards content in RequireAuth and RequireAdminAuth', () => {
    mockUsePublicConfig.mockReturnValue({
      config: { demo_mode: 'false' },
      loading: false,
      error: null,
    });
    mockUseUser.mockReturnValue({ user: null, loading: false });
    const { container } = renderWithIntl(
      <RequireAuth>
        <span>Secret Content</span>
      </RequireAuth>,
    );
    expect(container).toBeEmptyDOMElement();

    mockUseUser.mockReturnValue({
      user: { id: 1, username: 'member', is_admin: false },
      loading: false,
    });
    renderWithIntl(
      <RequireAdminAuth>
        <span>Admin Panel</span>
      </RequireAdminAuth>,
    );
    expect(screen.getByText('Access Denied')).toBeInTheDocument();
    expect(screen.queryByText('Admin Panel')).not.toBeInTheDocument();

    mockUseUser.mockReturnValue({
      user: { id: 1, username: 'root', is_admin: true },
      loading: false,
    });
    renderWithIntl(
      <RequireAdminAuth>
        <span>Admin Panel</span>
      </RequireAdminAuth>,
    );
    expect(screen.getByText('Admin Panel')).toBeInTheDocument();

    mockUsePublicConfig.mockReturnValue({
      config: { demo_mode: 'true' },
      loading: false,
      error: null,
    });
    renderWithIntl(
      <RequireAdminAuth>
        <span>Demo Blocked Panel</span>
      </RequireAdminAuth>,
    );
    expect(screen.queryByText('Demo Blocked Panel')).not.toBeInTheDocument();
  });

  it('supports manual CapWidget solving, error recovery, and token delivery', async () => {
    const user = userEvent.setup();
    const onToken = vi.fn();
    const onError = vi.fn();
    mockGetCapToken
      .mockRejectedValueOnce(new Error('Challenge timeout'))
      .mockResolvedValueOnce('solved-token');

    renderWithIntl(
      <CapWidget
        autoStart={false}
        scope='register'
        onToken={onToken}
        onError={onError}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Click to verify' }));
    expect(await screen.findByText('Challenge timeout')).toBeInTheDocument();
    expect(onError).toHaveBeenCalledTimes(1);

    await user.click(
      screen.getByRole('button', { name: /Challenge timeout/i }),
    );
    expect(await screen.findByText('Verification passed')).toBeInTheDocument();
    expect(onToken).toHaveBeenCalledWith('solved-token');
    expect(mockGetCapToken).toHaveBeenCalledWith('register');
  });
});
