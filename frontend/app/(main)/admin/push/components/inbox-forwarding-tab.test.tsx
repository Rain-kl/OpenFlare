// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { type InboxForwardingPolicy, PushService } from '@/lib/services/push';
import messages from '@/messages/zh-CN.json';

import { InboxForwardingTab } from './inbox-forwarding-tab';

const basePolicy: InboxForwardingPolicy = {
  enabled: false,
  routes: [
    {
      channel_id: 99,
      channel_name: 'deleted_webhook',
      channel_type: 'custom',
      channel_description: '',
      channel_enabled: false,
      channel_missing: true,
      target_required: false,
      has_default_target: true,
      min_priority: 'P1',
      targets: [],
    },
  ],
  channels: [
    {
      id: 1,
      name: 'lark_duty',
      description: 'Duty group',
      type: 'lark',
      enabled: true,
      target_required: false,
      has_default_target: true,
    },
    {
      id: 2,
      name: 'email_ops',
      description: 'Ops mail',
      type: 'email',
      enabled: true,
      target_required: true,
      has_default_target: false,
    },
  ],
};

function renderTab(client?: QueryClient) {
  const qc =
    client ??
    new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  return {
    client: qc,
    ...render(
      <QueryClientProvider client={qc}>
        <NextIntlClientProvider locale='zh-CN' messages={messages}>
          <InboxForwardingTab />
        </NextIntlClientProvider>
      </QueryClientProvider>,
    ),
  };
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe('InboxForwardingTab', () => {
  it('shows error state and retries when initial load fails', async () => {
    const getSpy = vi
      .spyOn(PushService, 'getInboxForwarding')
      .mockRejectedValueOnce(new Error('network error'))
      .mockResolvedValueOnce(basePolicy);

    renderTab();

    await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
    const retryBtn = screen.getByRole('alert').querySelector('button');
    expect(retryBtn).not.toBeNull();
    fireEvent.click(retryBtn as HTMLButtonElement);

    await waitFor(() =>
      expect(screen.getByTestId('forwarding-route-99')).toBeInTheDocument(),
    );
    expect(getSpy).toHaveBeenCalledTimes(2);
  });

  it('preserves unsaved draft edits across refetches', async () => {
    vi.spyOn(PushService, 'getInboxForwarding').mockResolvedValue({
      ...basePolicy,
      routes: [],
    });

    const { client } = renderTab();
    await waitFor(() =>
      expect(screen.getByTestId('forwarding-route-1')).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId('inbox-forwarding-enable'));
    fireEvent.click(screen.getByTestId('forwarding-channel-check-1'));
    expect(screen.getByTestId('inbox-forwarding-save')).toBeEnabled();

    await client.refetchQueries({
      queryKey: ['admin', 'push-inbox-forwarding'],
    });

    expect(screen.getByTestId('inbox-forwarding-enable')).toBeChecked();
    expect(screen.getByTestId('inbox-forwarding-save')).toBeEnabled();
  });

  it('validates unavailable routes, updates preview, and saves valid policy', async () => {
    vi.spyOn(PushService, 'getInboxForwarding').mockResolvedValue(basePolicy);
    const updateSpy = vi
      .spyOn(PushService, 'updateInboxForwarding')
      .mockImplementation(async (payload) => ({
        ...basePolicy,
        enabled: payload.enabled,
        routes: payload.routes.map((r) => ({
          channel_id: r.channel_id,
          channel_name: r.channel_id === 1 ? 'lark_duty' : 'email_ops',
          channel_type: r.channel_id === 1 ? 'lark' : 'email',
          channel_description: '',
          channel_enabled: true,
          channel_missing: false,
          target_required: r.channel_id === 2,
          has_default_target: r.channel_id === 1,
          min_priority: r.min_priority,
          targets: r.targets,
        })),
      }));

    renderTab();

    await waitFor(() =>
      expect(screen.getByTestId('forwarding-route-99')).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId('inbox-forwarding-enable'));
    fireEvent.click(screen.getByTestId('inbox-forwarding-save'));
    expect(updateSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('forwarding-channel-check-99'));
    fireEvent.click(screen.getByTestId('forwarding-channel-check-1'));
    expect(
      screen.getByTestId('inbox-forwarding-preview-result'),
    ).toHaveTextContent('lark_duty');

    fireEvent.click(screen.getByTestId('inbox-forwarding-save'));
    await waitFor(() =>
      expect(updateSpy).toHaveBeenCalledWith({
        enabled: true,
        routes: [{ channel_id: 1, min_priority: 'P1', targets: [] }],
      }),
    );
  });

  it('requires target when email channel is selected', async () => {
    vi.spyOn(PushService, 'getInboxForwarding').mockResolvedValue({
      ...basePolicy,
      routes: [],
    });
    const updateSpy = vi.spyOn(PushService, 'updateInboxForwarding');

    renderTab();

    await waitFor(() =>
      expect(screen.getByTestId('forwarding-route-2')).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId('inbox-forwarding-enable'));
    fireEvent.click(screen.getByTestId('forwarding-channel-check-2'));
    fireEvent.click(screen.getByTestId('inbox-forwarding-save'));
    expect(updateSpy).not.toHaveBeenCalled();

    fireEvent.change(screen.getByTestId('forwarding-target-2'), {
      target: { value: 'ops@example.com' },
    });
    fireEvent.click(screen.getByTestId('inbox-forwarding-save'));
    await waitFor(() => expect(updateSpy).toHaveBeenCalledTimes(1));
  });
});
