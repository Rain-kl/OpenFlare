export const attackCategories = [
  'sql_injection',
  'xss',
  'malicious_upload',
  'path_traversal',
  'file_inclusion',
  'command_injection',
  'ssrf',
  'xxe',
  'crlf_injection',
  'csrf',
  'java_injection',
  'java_deserialization',
  'php_injection',
  'php_deserialization',
  'template_injection',
  'generic_injection',
  'malformed_http',
] as const;

export const attackLevels = [
  'off',
  'observe',
  'essential',
  'balanced',
  'strict',
] as const;
export type AttackCategory = (typeof attackCategories)[number];
export type AttackLevel = (typeof attackLevels)[number];
export const attackRuleActions = ['off', 'enabled', 'observe'] as const;
export type AttackRuleAction = (typeof attackRuleActions)[number];
export type AttackRuleOverrides = Partial<Record<number, AttackRuleAction>>;

export type AttackGroupInput = {
  name: string;
  levels: Partial<Record<AttackCategory, AttackLevel>>;
  rule_overrides?: AttackRuleOverrides;
};
export type AttackGroup = AttackGroupInput & { id: number; updated_at: string };

export const whitelistPathMatches = [
  'exact',
  'prefix',
  'suffix',
  'regex',
] as const;
export type WhitelistPathMatch = (typeof whitelistPathMatches)[number];
export type RequestWhitelistInput = {
  domain: string;
  path_match: WhitelistPathMatch;
  path: string;
};
export type RequestWhitelistEntry = RequestWhitelistInput & { id: number };

export type AttackLog = {
  id: string;
  node_id: string;
  logged_at: string;
  remote_addr: string;
  region: string;
  host: string;
  path: string;
  status_code: number;
  action: 'blocked' | 'observed';
  reason: string;
  method: string;
  https: boolean;
  flow_id: number;
  flow_name: string;
  flow_node_id: string;
  attack_group_id?: number;
  attack_group_name?: string;
  anomaly_score?: number;
  rules?: {
    id: number;
    category: AttackCategory;
    message: string;
    level: AttackLevel | 'enabled';
  }[];
};

export type AttackEvent = {
  remote_addr: string;
  host: string;
  bucket_unix: number;
  first_unix: number;
  last_unix: number;
  count: number;
};

export type AttackLogRequest = {
  request: {
    message: string;
    truncated: boolean;
    body_omitted: boolean;
  } | null;
};

export type AttackLogFilter = {
  page?: number;
  page_size?: number;
  remote_addr?: string;
  host?: string;
  node_id?: string;
  action?: 'all' | AttackLog['action'];
  since?: number;
  until?: number;
  exact?: boolean;
};

export type AttackLogPage<T> = { total: number; results: T[] };
