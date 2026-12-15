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

export const defaultAttackBlockThreshold = 70;
export const minAttackBlockThreshold = 1;
export const maxAttackBlockThreshold = 1000;

export type AttackGroupInput = {
  name: string;
  levels: Partial<Record<AttackCategory, AttackLevel>>;
  rule_overrides?: AttackRuleOverrides;
  block_threshold?: number;
};
export type AttackGroup = AttackGroupInput & {
  id: number;
  block_threshold: number;
  updated_at: string;
};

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

export type AttackFamilyContribution = {
  family_id: string;
  units: number;
};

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
  flow_node_name?: string;
  flow_node_type?: string;
  attack_group_id?: number;
  attack_group_name?: string;
  anomaly_score?: number;
  snapshot_id?: string;
  policy_id?: string;
  scale_id?: string;
  inspection_status?: string;
  calibration_status?: string;
  raw_units?: number;
  raw_block_boundary?: number;
  protection_contract_version?: string;
  protected_patterns_matched?: string[];
  inspection_capability?: string;
  inspection_failure_reason?: string;
  decision_branch?: string;
  display_score?: number;
  max_evidence_weight?: number;
  group_count?: number;
  family_contributions?: AttackFamilyContribution[];
  candidate_decision?: string;
  actual_action?: string;
  decision_reason?: string;
  score_complete?: boolean;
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
