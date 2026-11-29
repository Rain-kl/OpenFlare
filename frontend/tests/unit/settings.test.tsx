import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import AccessTokenPage from '@/app/(main)/settings/access-token/page';
import NotificationsPage from '@/app/(main)/settings/notifications/page';
import { PasswordChangeCard } from '@/app/(main)/settings/profile/components/password-change-card';

const mockGetAccessTokens = vi.fn();
const mockCreateAccessToken = vi.fn();
const mockDeleteAccessToken = vi.fn();
const mockRotateAccessToken = vi.fn();
const mockChangePassword = vi.fn();
const mockSetShowBell = vi.fn();

vi.mock('@/lib/services/user', () => ({
  UserService: {
    getAccessTokens: (...args: unknown[]) => mockGetAccessTokens(...args),
    createAccessToken: (...args: unknown[]) => mockCreateAccessToken(...args),
    deleteAccessToken: (...args: unknown[]) => mockDeleteAccessToken(...args),
    rotateAccessToken: (...args: unknown[]) => mockRotateAccessToken(...args),
  },
}));

vi.mock('@/lib/services/auth', () => ({
  AuthService: {
    changePassword: (...args: unknown[]) => mockChangePassword(...args),
  },
}));

vi.mock('@/components/providers/auth-provider', () => ({
  useAuth: () => ({
    user: { id: 1, username: 'admin', is_admin: true },
  }),
}));

vi.mock('@/contexts/notification-settings-context', () => ({
  useNotificationSettings: () => ({
    showBell: true,
    setShowBell: mockSetShowBell,
  }),
}));

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

const messages = {
  runtime: {
    ui_breadcrumb: 'Breadcrumb',
    ui_loadingLabel: 'Loading',
    ui_closeLabel: 'Close',
  },
  common: {
    cancel: 'Cancel',
    confirm: 'Confirm',
    delete: 'Delete',
  },
  settings: {
    title: 'Settings',
    notifications: {
      breadcrumb: 'Notifications',
      display: 'Display',
      displayDesc: 'Notification display options',
      showBell: 'Show Notification Bell',
      showBellDesc: 'Display notification bell in header',
    },
    profile: {
      changePassword: 'Change Password',
      changePasswordDesc: 'Update your account password',
      passwordRiskWarning: 'Security Warning',
      mustChangePassword: 'Please change default password.',
      currentPassword: 'Current Password',
      currentPasswordPlaceholder: 'Enter current password',
      newPassword: 'New Password',
      newPasswordPlaceholder: 'Enter new password',
      confirmNewPassword: 'Confirm Password',
      confirmNewPasswordPlaceholder: 'Repeat new password',
      confirmChange: 'Save Password',
      submitting: 'Submitting...',
      passwordMismatch: 'Passwords do not match',
      passwordTooShort: 'Password too short',
      passwordChangeSuccess: 'Password changed',
      passwordChangeFailed: 'Failed to change password',
    },
    accessToken: {
      breadcrumb: 'Access Tokens',
      title: 'Personal Access Tokens',
      subtitle: 'Manage API keys',
      generate: 'Generate Token',
      securityTitle: 'Security Notice',
      securityBody: 'Keep tokens secret.',
      listTitle: 'Active Tokens',
      listDesc: 'Your tokens',
      adminBadge: 'Admin',
      userToken: 'User',
      createdAt: 'Created {date}',
      rotate: 'Rotate',
      revoke: 'Revoke',
      empty: 'No tokens yet',
      generateFirst: 'Create first token',
      name: 'Token Name',
      namePlaceholder: 'CI Token',
      nameRequired: 'Token name is required',
      createDesc: 'Create a new token',
      adminPermission: 'Admin Access',
      adminHint: 'Grant admin scope',
      generating: 'Generating...',
      generateAction: 'Create',
      createSuccess: 'Token created',
      createFailed: 'Create failed',
      readyTitle: 'Token Ready',
      importantTitle: 'Important',
      readyBody: 'Copy now.',
      savedConfirm: 'Done',
      copySuccess: 'Copied',
      copyFailed: 'Copy failed',
      deleteConfirmTitle: 'Revoke Token',
      deleteConfirm: 'Revoke {name}?',
      revoking: 'Revoking...',
      confirmRevoke: 'Revoke',
      deleteSuccess: 'Revoked',
      deleteFailed: 'Revoke failed',
      rotateConfirmTitle: 'Rotate Token',
      rotateConfirm: 'Rotate {name}?',
      rotating: 'Rotating...',
      confirmRotate: 'Rotate',
      rotateSuccess: 'Rotated',
      rotateFailed: 'Rotate failed',
    },
  },
};

function renderWithProviders(ui: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <NextIntlClientProvider locale='en' timeZone='UTC' messages={messages}>
      <QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('F09 user settings and notifications', () => {
  afterEach(() => {
    vi.clearAllMocks();
  });

  it('toggles notification bell preference on NotificationsPage', async () => {
    const user = userEvent.setup();
    renderWithProviders(<NotificationsPage />);

    const bellSwitch = screen.getByRole('switch', {
      name: 'Show Notification Bell',
    });
    expect(bellSwitch).toBeChecked();
    await user.click(bellSwitch);
    expect(mockSetShowBell).toHaveBeenCalledWith(false);
  });

  it('validates and submits password change in PasswordChangeCard', async () => {
    const user = userEvent.setup();
    const onSuccess = vi.fn();
    mockChangePassword.mockResolvedValue(undefined);

    renderWithProviders(
      <PasswordChangeCard needChangePassword onSuccess={onSuccess} />,
    );

    expect(screen.getByText('Security Warning')).toBeInTheDocument();
    await user.type(screen.getByLabelText('Current Password'), 'oldpass123');
    await user.type(screen.getByLabelText('New Password'), 'newpass123');
    await user.type(screen.getByLabelText('Confirm Password'), 'mismatch1');
    await user.click(screen.getByRole('button', { name: 'Save Password' }));
    expect(mockChangePassword).not.toHaveBeenCalled();

    const confirmInput = screen.getByLabelText('Confirm Password');
    await user.clear(confirmInput);
    await user.type(confirmInput, 'newpass123');
    await user.click(screen.getByRole('button', { name: 'Save Password' }));

    await waitFor(() => {
      expect(mockChangePassword).toHaveBeenCalledWith({
        old_password: 'oldpass123',
        new_password: 'newpass123',
      });
    });
    expect(onSuccess).toHaveBeenCalledTimes(1);
  });

  it('lists, creates, and revokes access tokens via ConfirmDialog', async () => {
    const user = userEvent.setup();
    mockGetAccessTokens.mockResolvedValue([
      {
        id: 7,
        user_id: 1,
        name: 'Deploy Key',
        masked_token: 'of_***1234',
        is_admin: false,
        created_at: '2026-06-01T00:00:00Z',
        updated_at: '2026-06-01T00:00:00Z',
      },
    ]);
    mockDeleteAccessToken.mockResolvedValue('');
    mockCreateAccessToken.mockResolvedValue({
      token: 'of_secret_token_value',
      record: {
        id: 8,
        user_id: 1,
        name: 'CLI Key',
        masked_token: 'of_***5678',
        is_admin: false,
        created_at: '2026-06-02T00:00:00Z',
        updated_at: '2026-06-02T00:00:00Z',
      },
    });

    renderWithProviders(<AccessTokenPage />);

    expect(await screen.findByText('Deploy Key')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Generate Token' }));
    await user.type(screen.getByLabelText('Token Name'), 'CLI Key');
    await user.click(screen.getByRole('button', { name: 'Create' }));

    expect(
      await screen.findByText('of_secret_token_value'),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Done' }));

    await user.click(screen.getByRole('button', { name: 'Revoke' }));
    expect(screen.getByText('Revoke Deploy Key?')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Revoke' }));

    await waitFor(() => {
      expect(mockDeleteAccessToken).toHaveBeenCalledWith(7);
    });
  });
});
