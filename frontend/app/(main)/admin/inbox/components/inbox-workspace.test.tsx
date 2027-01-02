// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { InboxService, type InboxMessage } from '@/lib/services/inbox';
import messages from '@/messages/zh-CN.json';

import { InboxWorkspace } from './inbox-workspace';

const replaceMock = vi.fn();

vi.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams(),
  useRouter: () => ({ replace: replaceMock }),
  usePathname: () => '/admin/inbox',
}));

const p1Message: InboxMessage = {
  id: 10,
  source: 'node_observability',
  event_id: 'evt-10',
  priority: 'P1',
  title: 'NRT-02 CPU critical',
  content: 'CPU reached 94.2%',
  link: '/nodes/detail?id=42',
  link_text: '查看节点详情',
  created_at: '2027-01-02T10:00:00Z',
  read: false,
};

const p3NoLink: InboxMessage = {
  id: 9,
  source: 'node_observability',
  event_id: 'evt-9',
  priority: 'P3',
  title: 'LAX-01 memory recovered',
  content: 'Memory returned to 62%',
  link: '',
  link_text: '',
  created_at: '2027-01-02T09:50:00Z',
  read: true,
};

function renderWorkspace() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale='zh-CN' messages={messages}>
        <InboxWorkspace />
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  vi.restoreAllMocks();
  replaceMock.mockReset();
});

describe('InboxWorkspace', () => {
  it('auto-marks opened unread message once, preserves focus when toggling unread, and keeps detail open under unread filter', async () => {
    vi.spyOn(InboxService, 'getSummary').mockResolvedValue({
      unread_count: 1,
      latest_message_id: 10,
    });
    vi.spyOn(InboxService, 'listMessages').mockImplementation(
      async (params) => ({
        total: params?.unread ? 0 : 2,
        results: params?.unread ? [] : [p1Message, p3NoLink],
        max_message_id: 10,
        sources: ['node_observability'],
      }),
    );
    vi.spyOn(InboxService, 'getMessage').mockImplementation(async (id) =>
      id === 10 ? p1Message : p3NoLink,
    );
    const setReadStateSpy = vi
      .spyOn(InboxService, 'setReadState')
      .mockImplementation(async (id, read) => ({
        ...(id === 10 ? p1Message : p3NoLink),
        read,
      }));

    renderWorkspace();

    await waitFor(() =>
      expect(screen.getByTestId('inbox-row-10')).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId('inbox-row-10'));
    await waitFor(() =>
      expect(screen.getByTestId('inbox-detail-panel')).toBeInTheDocument(),
    );
    await waitFor(() => expect(setReadStateSpy).toHaveBeenCalledWith(10, true));
    expect(replaceMock).toHaveBeenCalledWith('/admin/inbox?id=10', {
      scroll: false,
    });
    expect(screen.getByTestId('inbox-detail-link')).toHaveAttribute(
      'href',
      '/nodes/detail?id=42',
    );

    // Toggle back to unread: keeps focus on toggle button and must NOT auto-mark read again.
    const toggleBtn = screen.getByTestId('inbox-toggle-read');
    toggleBtn.focus();
    fireEvent.click(toggleBtn);
    await waitFor(() =>
      expect(setReadStateSpy).toHaveBeenCalledWith(10, false),
    );
    expect(setReadStateSpy).toHaveBeenCalledTimes(2);
    expect(document.activeElement).toBe(toggleBtn);

    // Switching to unread filter keeps the open detail panel mounted.
    fireEvent.click(screen.getByTestId('inbox-filter-unread'));
    await waitFor(() =>
      expect(
        screen.getByTestId('inbox-filtered-empty-state'),
      ).toBeInTheDocument(),
    );
    expect(screen.getByTestId('inbox-detail-panel')).toBeInTheDocument();

    // Selecting a message without link hides the action button.
    fireEvent.click(screen.getByTestId('inbox-clear-filters'));
    await waitFor(() =>
      expect(screen.getByTestId('inbox-row-9')).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId('inbox-row-9'));
    await waitFor(() =>
      expect(screen.queryByTestId('inbox-detail-link')).not.toBeInTheDocument(),
    );
  });

  it('shows empty state when inbox has no messages and disables batch read', async () => {
    vi.spyOn(InboxService, 'getSummary').mockResolvedValue({
      unread_count: 0,
      latest_message_id: 0,
    });
    vi.spyOn(InboxService, 'listMessages').mockResolvedValue({
      total: 0,
      results: [],
      max_message_id: 0,
      sources: [],
    });

    renderWorkspace();

    await waitFor(() =>
      expect(screen.getByTestId('inbox-empty-state')).toBeInTheDocument(),
    );
    expect(screen.getByTestId('inbox-batch-read-button')).toBeDisabled();
  });

  it('passes selected priority filter and upper bound on filtered batch read', async () => {
    vi.spyOn(InboxService, 'getSummary').mockResolvedValue({
      unread_count: 2,
      latest_message_id: 10,
    });
    vi.spyOn(InboxService, 'listMessages').mockResolvedValue({
      total: 2,
      results: [p1Message, p3NoLink],
      max_message_id: 10,
      sources: ['node_observability'],
    });
    const markBatchSpy = vi
      .spyOn(InboxService, 'markReadBatch')
      .mockResolvedValue({ updated: 1 });

    renderWorkspace();

    await waitFor(() =>
      expect(screen.getByTestId('inbox-filter-priority')).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId('inbox-filter-priority'));
    const p1Options = await screen.findAllByRole('option');
    fireEvent.click(p1Options[2]); // P1 option (all=0, P0=1, P1=2)

    await waitFor(() =>
      expect(screen.getByTestId('inbox-batch-read-button')).toBeEnabled(),
    );
    fireEvent.click(screen.getByTestId('inbox-batch-read-button'));
    await waitFor(() =>
      expect(markBatchSpy).toHaveBeenCalledWith({
        priority: 'P1',
        source: undefined,
        max_message_id: 10,
      }),
    );
  });
});
