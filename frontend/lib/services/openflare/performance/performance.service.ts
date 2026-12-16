import { OpenFlareBaseService } from '../base.service';
import type {
  PerformancePolicies,
  PerformancePolicy,
  SitePerformancePolicies,
} from './types';

abstract class PolicyService extends OpenFlareBaseService {
  static save(
    id: number | undefined,
    policy: Pick<PerformancePolicy, 'name' | 'settings'>,
  ) {
    return this.post<PerformancePolicy>(id ? `/${id}/update` : '/', policy);
  }

  static remove(id: number) {
    return this.post<void>(`/${id}/delete`);
  }
}

export class PerformanceService extends PolicyService {
  protected static override readonly basePath =
    '/api/v1/d/performance-policies';

  static list() {
    return this.get<PerformancePolicies>('/');
  }

  static assign(id: number, nodeIDs: string[]) {
    return this.post<void>(`/${id}/assign`, { node_ids: nodeIDs });
  }
}

export const sitePerformanceQueryKey = [
  'openflare',
  'site-performance-policies',
] as const;

export class SitePerformanceService extends PolicyService {
  protected static override readonly basePath =
    '/api/v1/d/site-performance-policies';

  static list() {
    return this.get<SitePerformancePolicies>('/');
  }
  static assign(policyId: number, siteIds: number[]) {
    return this.post<void>('/assign', {
      policy_id: policyId,
      site_ids: siteIds,
    });
  }
}
