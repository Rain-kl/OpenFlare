import type { WAFRuleNode } from '@/lib/services/openflare';

export const WAF_NODE_TYPE_LABEL_KEYS = {
  start: 'start_d2bb025a',
  ip_match: 'ip_match_43f4b6d4',
  geo_match: 'geography_match_9acb08c4',
  ua_check: 'ua_check_b56dac23',
  security_check: 'security_checks_e09822e6',
  pow: 'pow_challenge_3c043088',
  allow: 'allow_1e9f2561',
  block: 'block_2a366d09',
} as const satisfies Record<WAFRuleNode['type'], string>;

export type WAFRuleNodeType = WAFRuleNode['type'];

export function isWAFRuleNodeType(value?: string): value is WAFRuleNodeType {
  return Boolean(value && value in WAF_NODE_TYPE_LABEL_KEYS);
}

/**
 * Resolves a human-readable WAF node title from a custom label or node type translation.
 */
export function resolveWAFNodeTitle(
  node: { type?: string; label?: string },
  translate: (
    key: (typeof WAF_NODE_TYPE_LABEL_KEYS)[WAFRuleNodeType],
  ) => string,
): string | null {
  const custom = node.label?.trim();
  if (custom) return custom;
  if (isWAFRuleNodeType(node.type)) {
    return translate(WAF_NODE_TYPE_LABEL_KEYS[node.type]);
  }
  return null;
}
