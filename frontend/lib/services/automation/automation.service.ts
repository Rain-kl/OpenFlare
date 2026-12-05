import { AxiosHeaders } from 'axios';
import { BaseService } from '@/lib/services/core';
import type {
  AutomationAuditFilters,
  AutomationAuditPage,
  MCPSettings,
} from './types';

export class AutomationService extends BaseService {
  protected static readonly basePath = '/api/v1/admin/automation';

  static getMCPSettings() {
    return this.get<MCPSettings>('/mcp');
  }

  static listAudit(
    filters: AutomationAuditFilters & { page: number; page_size: number },
    signal: AbortSignal,
  ) {
    return this.get<AutomationAuditPage>(
      '/audit-logs',
      { ...filters },
      { headers: new AxiosHeaders(), signal },
    );
  }

  static revokeGrants() {
    return this.delete<void>('/grants');
  }
}
