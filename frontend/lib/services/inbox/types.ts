// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

export type InboxPriority = 'P0' | 'P1' | 'P2' | 'P3';

export interface InboxSummary {
  unread_count: number;
  latest_message_id: number;
}

export interface InboxMessage {
  id: number;
  source: string;
  event_id: string;
  priority: InboxPriority;
  title: string;
  content: string;
  link: string;
  link_text: string;
  created_at: string;
  read: boolean;
  read_at?: string;
}

export interface ListInboxMessagesParams {
  unread?: boolean;
  priority?: InboxPriority;
  source?: string;
  page?: number;
  page_size?: number;
}

export interface ListInboxMessagesResponse {
  total: number;
  results: InboxMessage[];
  max_message_id: number;
  sources: string[];
}

export interface SetInboxReadStateRequest {
  read: boolean;
}

export interface MarkInboxReadBatchRequest {
  priority?: InboxPriority;
  source?: string;
  max_message_id: number;
}

export interface MarkInboxReadBatchResponse {
  updated: number;
}
