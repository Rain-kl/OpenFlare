import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react';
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
import { LoginForm } from '@/components/auth/login-form';
import en from '@/messages/en.json';

const mockLogin = vi.fn();
vi.mock('@/lib/services/auth', () => ({
  AuthService: {
    login: (...args: unknown[]) => mockLogin(...args),
    getAuthSources: async () => [],
  },
}));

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
    login: en.auth.login,
    otp: en.auth.otp,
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

  it('uses a fresh Cap token for email verification and each retry', async () => {
    const user = userEvent.setup();
    const setUser = vi.fn();
    mockUseUser.mockReturnValue({ setUser });
    mockUsePublicConfig.mockReturnValue({
      config: { cap_login_enabled: 'true', cap_auto_solve: 'true' },
    });
    mockGetCapToken
      .mockResolvedValueOnce('password-token')
      .mockResolvedValueOnce('otp-token')
      .mockResolvedValueOnce('retry-token');
    mockLogin
      .mockRejectedValueOnce(new Error('need_email_code:a***@example.com'))
      .mockRejectedValueOnce(new Error('Invalid code'))
      .mockResolvedValueOnce({ id: '1' });

    renderWithIntl(
      <QueryClientProvider client={new QueryClient()}>
        <LoginForm />
      </QueryClientProvider>,
    );
    await user.type(screen.getByRole('textbox'), 'alice');
    await user.type(document.getElementById('password')!, 'password{Enter}');
    await screen.findByText(en.auth.otp.title);
    await screen.findByText(messages.auth.capWidget.verificationPassed);
    const otp = screen.getByRole('textbox');
    fireEvent.change(otp, { target: { value: '123456' } });
    expect(await screen.findByRole('alert')).toHaveTextContent('Invalid code');
    await screen.findByText(messages.auth.capWidget.verificationPassed);
    fireEvent.change(otp, { target: { value: '' } });
    fireEvent.change(otp, { target: { value: '654321' } });

    await waitFor(() => expect(setUser).toHaveBeenCalledWith({ id: '1' }));
    expect(
      mockLogin.mock.calls.map(([req, headers]) => [
        req.code,
        headers['X-Cap-Token'],
      ]),
    ).toEqual([
      [undefined, 'password-token'],
      ['123456', 'otp-token'],
      ['654321', 'retry-token'],
    ]);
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
