export interface MCPSettings {
  enabled: boolean;
  configuration_error?: 'session_secret_too_short';
  client_name?: string;
  mcp_url?: string;
  instance_id?: string;
}

export interface ConsentDetails {
  client_name: string;
  redirect_uri: string;
  scopes: string[];
}

export interface AutomationAuditEntry {
  request_id: string;
  user_id: string;
  username: string;
  grant_id: string;
  transport: 'cli' | 'mcp';
  client_ip: string;
  operation_id: string;
  effect: '' | 'read' | 'write';
  method: string;
  path: string;
  target_summary: string;
  idempotency_key_hash: string;
  idempotent_replayed: boolean;
  status_code: number;
  error_code: string;
  duration_ms: number;
  created_at: string;
}

export interface AutomationAuditFilters {
  transport?: AutomationAuditEntry['transport'];
  operation?: string;
  search?: string;
  status_code?: number;
  replayed?: boolean;
  from?: string;
  to?: string;
}

export interface AutomationAuditPage {
  total: number;
  results: AutomationAuditEntry[];
}
