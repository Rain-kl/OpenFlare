import type {
  PerformanceParameter,
  PerformanceRule,
  PerformanceSettings,
  PerformanceValue,
  SitePerformancePolicies,
} from '@/lib/services/openflare';

export const MAX_RULES = 32;

export const HTTP_METHODS = [
  'GET',
  'POST',
  'PUT',
  'PATCH',
  'DELETE',
  'HEAD',
  'OPTIONS',
] as const;

export const QUICK_MIME_TYPES = [
  'text/event-stream',
  'application/json',
  'text/*',
] as const;

export const STREAM_PARAMETER_KEYS = new Set([
  'response_header_timeout',
  'response_body_timeout',
  'downstream_write_timeout',
  'upstream_identity',
  'flush_immediately',
]);

export const PARAMETER_UNIT_KEYS: Record<string, string> = {
  max_retries: 'count',
  cache_max_lock_retries: 'count',
  connection_timeout: 'seconds',
  total_connection_timeout: 'seconds',
  read_timeout: 'seconds',
  write_timeout: 'seconds',
  idle_timeout: 'seconds',
  response_header_timeout: 'seconds',
  response_body_timeout: 'seconds',
  downstream_write_timeout: 'seconds',
  cache_lock_wait_timeout: 'seconds',
  cache_max_object_mib: 'mib',
  gzip_min_length: 'bytes',
  gzip_level: 'level',
};

const HTTP_TOKEN_RE = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
const PATH_RE = /^\/[^?#\s]*$/;

export type RuleErrorCode =
  | 'matchRequired'
  | 'settingsRequired'
  | 'invalidMethod'
  | 'invalidPath'
  | 'invalidHeaderPair'
  | 'invalidHeaderName'
  | 'invalidContentType'
  | 'invalidStatus'
  | 'invalidParamPhase'
  | 'invalidRange'
  | 'verifyHostnameRequiresCert'
  | 'totalTimeoutTooSmall';

export type RuleValidationErrors = Record<string, RuleErrorCode>;

export function getRuleParameters(
  phase: PerformanceRule['phase'],
  schema: SitePerformancePolicies,
): PerformanceParameter[] {
  return (
    (phase === 'request'
      ? schema.rule_parameters
      : schema.response_parameters) ?? []
  );
}

export function getRuleParameterGroup(param: PerformanceParameter): string {
  if (STREAM_PARAMETER_KEYS.has(param.key)) return 'stream';
  return param.group;
}

export function buildPresetRules(kind: 'stream' | 'llm'): PerformanceRule[] {
  const rules: PerformanceRule[] = [];
  if (kind === 'llm') {
    rules.push({
      phase: 'request',
      match: { method: 'POST', path_prefix: '/v1/' },
      settings: { response_header_timeout: 180, write_timeout: 60 },
    });
  }
  rules.push({
    phase: 'response',
    match: { content_type: 'text/event-stream' },
    settings: {
      gzip_enabled: false,
      cache_no_store: true,
      flush_immediately: true,
      response_body_timeout: 90,
    },
  });
  return rules;
}

export function validateRuleDetails(
  rule: PerformanceRule,
  schema: SitePerformancePolicies,
): RuleValidationErrors {
  const errors: RuleValidationErrors = {};
  const { match, settings, phase } = rule;
  const fields = getRuleParameters(phase, schema);
  const hasCondition = Object.values(match).some(
    (value) => value !== undefined && String(value).trim() !== '',
  );
  if (!hasCondition) errors._match = 'matchRequired';

  if (match.method !== undefined && match.method !== '') {
    if (
      !HTTP_TOKEN_RE.test(match.method) ||
      match.method !== match.method.toUpperCase()
    ) {
      errors.method = 'invalidMethod';
    }
  }
  if (match.path && match.path_prefix) {
    errors.path = 'invalidPath';
    errors.path_prefix = 'invalidPath';
  } else {
    if (match.path !== undefined && !PATH_RE.test(match.path)) {
      errors.path = 'invalidPath';
    }
    if (match.path_prefix !== undefined && !PATH_RE.test(match.path_prefix)) {
      errors.path_prefix = 'invalidPath';
    }
  }

  const hasHeaderName = Boolean(match.header_name?.trim());
  const hasHeaderValue = Boolean(match.header_value?.trim());
  if (hasHeaderName !== hasHeaderValue) {
    errors.header = 'invalidHeaderPair';
  } else if (
    hasHeaderName &&
    match.header_name &&
    !HTTP_TOKEN_RE.test(match.header_name)
  ) {
    errors.header = 'invalidHeaderName';
  }

  if (phase === 'response') {
    if (match.content_type !== undefined && match.content_type !== '') {
      const parts = match.content_type.split('/');
      const major = parts[0] ?? '';
      const minor = parts[1] ?? '';
      const valid =
        parts.length === 2 &&
        HTTP_TOKEN_RE.test(major) &&
        HTTP_TOKEN_RE.test(minor) &&
        !major.includes('*') &&
        (minor === '*' || !minor.includes('*'));
      if (!valid) errors.content_type = 'invalidContentType';
    }
    if (match.status !== undefined) {
      if (
        typeof match.status !== 'number' ||
        !Number.isInteger(match.status) ||
        match.status < 200 ||
        match.status > 599
      ) {
        errors.status = 'invalidStatus';
      }
    }
  }

  const settingEntries = Object.entries(settings);
  if (!settingEntries.length) errors._settings = 'settingsRequired';

  for (const [key, value] of settingEntries) {
    const field = fields.find((item) => item.key === key);
    if (!field) {
      errors[`s_${key}`] = 'invalidParamPhase';
      continue;
    }
    if (field.min !== undefined && field.max !== undefined) {
      if (
        typeof value !== 'number' ||
        !Number.isInteger(value) ||
        value < field.min ||
        value > field.max
      ) {
        errors[`s_${key}`] = 'invalidRange';
      }
    }
  }

  if (settings.verify_hostname === true && settings.verify_cert === false) {
    errors.s_verify_hostname = 'verifyHostnameRequiresCert';
  }
  if (
    typeof settings.connection_timeout === 'number' &&
    typeof settings.total_connection_timeout === 'number' &&
    settings.total_connection_timeout > 0 &&
    settings.total_connection_timeout < settings.connection_timeout
  ) {
    errors.s_total_connection_timeout = 'totalTimeoutTooSmall';
  }

  return errors;
}

export function invalidRule(
  rule: PerformanceRule,
  schema: SitePerformancePolicies,
): boolean {
  return Object.keys(validateRuleDetails(rule, schema)).length > 0;
}

export function getFirstRuleErrorTarget(
  errors: RuleValidationErrors,
): string | null {
  for (const key of [
    'content_type',
    'status',
    'method',
    'path',
    'path_prefix',
    'header',
  ]) {
    if (errors[key]) return key === 'header' ? 'header_name' : key;
  }
  const settingError = Object.keys(errors).find((key) => key.startsWith('s_'));
  if (settingError) return settingError.slice(2);
  return null;
}

export interface IndexedRule {
  rule: PerformanceRule;
  index: number;
  phaseIndex: number;
}

export function splitRulesByPhase(rules: PerformanceRule[]): {
  request: IndexedRule[];
  response: IndexedRule[];
} {
  const request: IndexedRule[] = [];
  const response: IndexedRule[] = [];
  rules.forEach((rule, index) => {
    if (rule.phase === 'request') {
      request.push({ rule, index, phaseIndex: request.length });
    } else {
      response.push({ rule, index, phaseIndex: response.length });
    }
  });
  return { request, response };
}

export function moveRuleWithinPhase(
  rules: PerformanceRule[],
  index: number,
  offset: -1 | 1,
): { next: PerformanceRule[]; movedTo: number } | null {
  const current = rules[index];
  if (!current) return null;
  const samePhaseIndices = rules
    .map((item, i) => (item.phase === current.phase ? i : -1))
    .filter((i) => i !== -1);
  const localPos = samePhaseIndices.indexOf(index);
  const targetLocalPos = localPos + offset;
  if (targetLocalPos < 0 || targetLocalPos >= samePhaseIndices.length) {
    return null;
  }
  const targetIndex = samePhaseIndices[targetLocalPos];
  const next = rules.slice();
  [next[index], next[targetIndex]] = [next[targetIndex], next[index]];
  return { next, movedTo: targetIndex };
}

export interface SimulatorInput {
  method: string;
  path: string;
  header_name: string;
  header_value: string;
  content_type: string;
  status: string;
}

export type EffectiveSourceKind = 'site' | 'request' | 'response';

export interface EffectiveSource {
  kind: EffectiveSourceKind;
  phaseRank?: number;
  value: PerformanceValue;
  ignoredSamePhase?: boolean;
}

export interface SimulatedEntry {
  key: string;
  effective: EffectiveSource;
  overridden: EffectiveSource[];
}

export function ruleMatchesSimulation(
  rule: PerformanceRule,
  input: SimulatorInput,
): boolean {
  const { match, phase } = rule;
  const hasAny = Object.values(match).some(
    (value) => value !== undefined && String(value).trim() !== '',
  );
  if (!hasAny) return false;

  if (
    match.method &&
    input.method.trim().toUpperCase() !== match.method.toUpperCase()
  ) {
    return false;
  }
  if (match.path && input.path !== match.path) return false;
  if (match.path_prefix && !input.path.startsWith(match.path_prefix)) {
    return false;
  }
  if (match.header_name || match.header_value) {
    if (!match.header_name || !match.header_value) return false;
    if (
      input.header_name.trim().toLowerCase() !== match.header_name.toLowerCase()
    ) {
      return false;
    }
    if (input.header_value !== match.header_value) return false;
  }
  if (phase === 'response') {
    if (match.content_type) {
      const actual = (input.content_type.split(';')[0] ?? '')
        .trim()
        .toLowerCase();
      const want = match.content_type.toLowerCase();
      if (want.endsWith('/*')) {
        if (!actual.startsWith(want.slice(0, -1))) return false;
      } else if (actual !== want) {
        return false;
      }
    }
    if (match.status !== undefined) {
      const parsed = Number(input.status.trim());
      if (!input.status.trim() || parsed !== match.status) return false;
    }
  }
  return true;
}

export function simulateEffectiveSettings(
  baseSettings: PerformanceSettings,
  rules: PerformanceRule[],
  input: SimulatorInput,
): {
  matchedRequests: number[];
  matchedResponses: number[];
  entries: SimulatedEntry[];
} {
  const map = new Map<string, SimulatedEntry>();
  const matchedRequests: number[] = [];
  const matchedResponses: number[] = [];

  const apply = (
    key: string,
    value: PerformanceValue,
    kind: EffectiveSourceKind,
    phaseRank?: number,
  ) => {
    if (value === '') return;
    const existing = map.get(key);
    if (!existing) {
      map.set(key, {
        key,
        effective: { kind, phaseRank, value },
        overridden: [],
      });
      return;
    }
    if (existing.effective.kind === kind) {
      existing.overridden.push({
        kind,
        phaseRank,
        value,
        ignoredSamePhase: true,
      });
      return;
    }
    existing.overridden.push(existing.effective);
    existing.effective = { kind, phaseRank, value };
  };

  for (const [key, value] of Object.entries(baseSettings)) {
    apply(key, value, 'site');
  }

  const { request, response } = splitRulesByPhase(rules);
  for (const item of request) {
    if (!ruleMatchesSimulation(item.rule, input)) continue;
    matchedRequests.push(item.phaseIndex + 1);
    for (const [key, value] of Object.entries(item.rule.settings)) {
      apply(key, value, 'request', item.phaseIndex + 1);
    }
  }
  for (const item of response) {
    if (!ruleMatchesSimulation(item.rule, input)) continue;
    matchedResponses.push(item.phaseIndex + 1);
    for (const [key, value] of Object.entries(item.rule.settings)) {
      apply(key, value, 'response', item.phaseIndex + 1);
    }
  }

  return {
    matchedRequests,
    matchedResponses,
    entries: [...map.values()],
  };
}
