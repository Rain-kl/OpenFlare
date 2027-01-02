// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

import { BaseService } from '@/lib/services/core';
import type {
  InboxMessage,
  InboxSummary,
  ListInboxMessagesParams,
  ListInboxMessagesResponse,
  MarkInboxReadBatchRequest,
  MarkInboxReadBatchResponse,
} from './types';

/**
 * 管理员站内信服务类
 */
export class InboxService extends BaseService {
  protected static readonly basePath = '/api/v1/admin/inbox';

  /**
   * 获取当前管理员未读摘要与最新消息 ID
   */
  static async getSummary(): Promise<InboxSummary> {
    return this.get<InboxSummary>('/summary');
  }

  /**
   * 分页查询站内信列表
   */
  static async listMessages(
    params: ListInboxMessagesParams = {},
  ): Promise<ListInboxMessagesResponse> {
    return this.get<ListInboxMessagesResponse>(
      '/messages',
      params as unknown as Record<string, unknown>,
    );
  }

  /**
   * 获取单封站内信详情（无已读副作用）
   */
  static async getMessage(id: number): Promise<InboxMessage> {
    return this.get<InboxMessage>(`/messages/${id}`);
  }

  /**
   * 幂等更新单封站内信的已读状态
   */
  static async setReadState(id: number, read: boolean): Promise<InboxMessage> {
    return this.put<InboxMessage>(`/messages/${id}/read-state`, { read });
  }

  /**
   * 批量将符合筛选条件且不超过 max_message_id 的未读消息标为已读
   */
  static async markReadBatch(
    payload: MarkInboxReadBatchRequest,
  ): Promise<MarkInboxReadBatchResponse> {
    return this.post<MarkInboxReadBatchResponse>(
      '/read-all',
      payload as unknown as Record<string, unknown>,
    );
  }
}
