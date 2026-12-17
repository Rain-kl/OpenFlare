export type PerformanceValue = boolean | number | string;
export type PerformanceSettings = Record<string, PerformanceValue>;

export interface PerformanceRule {
  phase: 'request' | 'response';
  match: {
    method?: string;
    path?: string;
    path_prefix?: string;
    header_name?: string;
    header_value?: string;
    content_type?: string;
    status?: number;
  };
  settings: PerformanceSettings;
}

export interface PerformanceParameter {
  key: string;
  group: string;
  default: PerformanceValue;
  min?: number;
  max?: number;
  choices?: string[];
}

export interface PerformancePolicy {
  id: number;
  name: string;
  is_default: boolean;
  settings: Record<string, PerformanceValue | PerformanceRule[]> & {
    rules?: PerformanceRule[];
  };
}

export interface PerformanceNode {
  node_id: string;
  name: string;
  status: string;
  policy_id: number | null;
}

export interface PerformancePolicies {
  policies: PerformancePolicy[];
  nodes: PerformanceNode[];
  parameters: PerformanceParameter[];
}

export interface PerformanceSite {
  id: number;
  site_name: string;
  policy_id: number;
}

export interface SitePerformancePolicies {
  policies: PerformancePolicy[];
  sites: PerformanceSite[];
  rule_parameters?: PerformanceParameter[];
  response_parameters?: PerformanceParameter[];
  parameters: PerformanceParameter[];
}
