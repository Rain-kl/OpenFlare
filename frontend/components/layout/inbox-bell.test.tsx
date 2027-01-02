// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { INBOX_DETAIL_QUERY_KEY } from '@/hooks/use-inbox';
import { InboxService, type InboxMessage } from '@/lib/services/inbox';
import messages from '@/messages/zh-CN.json';

import { InboxBell } from './inbox-bell';

const pushMock = vi.fn();
let mockUser: { is_admin: boolean } | null = { is_admin: true };
let mockShowBell = true;

vi.mock('next/navigation', () => ({
  useRouter: () => ({ push: pushMock }),
}));

vi.mock('@/contexts/user-context', () => ({
  useUser: () => ({ user: mockUser }),
}));

vi.mock('@/contexts/notification-settings-context', () => ({
  useNotificationSettings: () => ({
    showBell: mockShowBell,
    isMounted: true,
    setShowBell: vi.fn(),
  }),
}));

const sampleMessages: InboxMessage[] = [
  {
    id: 12,
    source: 'node_observability',
    event_id: 'evt-12',
    priority: 'P1',
    title: 'Node CPU high',
    content: 'NRT-02 reached 94.2%',
    link: '/nodes/detail?id=42',
    link_text: 'View node',
    created_at: '2027-01-02T10:00:00Z',
    read: false,
  },
];

function renderBell(client?: QueryClient) {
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
          <InboxBell />
        </NextIntlClientProvider>
      </QueryClientProvider>,
    ),
  };
}

beforeEach(() => {
  mockUser = { is_admin: true };
  mockShowBell = true;
  pushMock.mockReset();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('InboxBell', () => {
  it('shows unread dot and aria count, opens popover without marking read, and invalidates detail on mark-all-read', async () => {
    vi.spyOn(InboxService, 'getSummary').mockResolvedValue({
      unread_count: 2,
      latest_message_id: 12,
    });
    vi.spyOn(InboxService, 'listMessages').mockResolvedValue({
      total: 1,
      results: sampleMessages,
      max_message_id: 12,
      sources: ['node_observability'],
    });
    const setReadStateSpy = vi.spyOn(InboxService, 'setReadState');
    const markBatchSpy = vi
      .spyOn(InboxService, 'markReadBatch')
      .mockResolvedValue({ updated: 2 });

    const { client } = renderBell();
    const invalidateSpy = vi.spyOn(client, 'invalidateQueries');

    await waitFor(() =>
      expect(screen.getByTestId('inbox-bell-dot')).toBeInTheDocument(),
    );
    expect(screen.getByTestId('inbox-bell-button')).toHaveAttribute(
      'aria-label',
      '站内信，2 封未读',
    );

    fireEvent.click(screen.getByTestId('inbox-bell-button'));
    await waitFor(() =>
      expect(screen.getByTestId('inbox-bell-item-12')).toBeInTheDocument(),
    );
    expect(setReadStateSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('inbox-bell-read-all'));
    await waitFor(() =>
      expect(markBatchSpy).toHaveBeenCalledWith({ max_message_id: 12 }),
    );
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: INBOX_DETAIL_QUERY_KEY,
    });
  });

  it('preserves previous unread count when summary refetch fails and shows retry button', async () => {
    const getSummarySpy = vi
      .spyOn(InboxService, 'getSummary')
      .mockResolvedValueOnce({ unread_count: 3, latest_message_id: 12 })
      .mockRejectedValueOnce(new Error('network down'));
    vi.spyOn(InboxService, 'listMessages').mockResolvedValue({
      total: 1,
      results: sampleMessages,
      max_message_id: 12,
      sources: ['node_observability'],
    });

    renderBell();

    await waitFor(() =>
      expect(screen.getByTestId('inbox-bell-button')).toHaveAttribute(
        'aria-label',
        '站内信，3 封未读',
      ),
    );

    fireEvent.click(screen.getByTestId('inbox-bell-button'));
    await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument());
    expect(screen.getByTestId('inbox-bell-button')).toHaveAttribute(
      'aria-label',
      '站内信，3 封未读',
    );
    expect(getSummarySpy).toHaveBeenCalledTimes(2);
  });

  it('stays hidden for non-admin users or when showBell is disabled', () => {
    mockUser = { is_admin: false };
    const { unmount } = renderBell();
    expect(screen.queryByTestId('inbox-bell-button')).not.toBeInTheDocument();
    unmount();

    mockUser = { is_admin: true };
    mockShowBell = false;
    renderBell();
    expect(screen.queryByTestId('inbox-bell-button')).not.toBeInTheDocument();
  });
});
