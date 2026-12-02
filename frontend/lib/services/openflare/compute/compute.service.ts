import type { InternalAxiosRequestConfig } from 'axios';

import { apiConfig } from '@/lib/services/core/config';

import { OpenFlareBaseService } from '../base.service';
import type {
  ComputeDeployment,
  ComputeMetricBucket,
  ComputeProject,
} from './types';

export const computeQueryKey = ['openflare', 'compute'] as const;
export const computeProjectKey = (id: number) =>
  [...computeQueryKey, id] as const;
export const computeDeploymentsKey = (id: number) =>
  [...computeProjectKey(id), 'deployments'] as const;
export const computeDeploymentKey = (id: number, version: number | null) =>
  [...computeDeploymentsKey(id), version] as const;
export const computePageSize = 50;

export class ComputeService extends OpenFlareBaseService {
  protected static override readonly basePath = '/api/v1/d/compute';

  static listProjects(before = 0) {
    return this.get<ComputeProject[]>('/', { before, limit: computePageSize });
  }

  static getProject(id: number) {
    return this.get<ComputeProject>(`/${id}`);
  }

  static getMetrics(
    id: number,
    hours: number,
    deployment: number,
    node: string,
  ) {
    return this.get<ComputeMetricBucket[]>(`/${id}/metrics`, {
      hours,
      deployment_id: deployment || undefined,
      node_id: node || undefined,
    });
  }

  static createProject(name: string) {
    return this.post<ComputeProject>('/', { name });
  }

  static listDeployments(projectId: number, before = 0) {
    return this.get<ComputeDeployment[]>(`/${projectId}/deployments`, {
      before,
      limit: computePageSize,
    });
  }

  static getDeployment(projectId: number, version: number) {
    return this.get<ComputeDeployment>(`/${projectId}/deployments/${version}`);
  }

  static importDeployment(projectId: number, form: FormData) {
    return this.post<ComputeDeployment>(`/${projectId}/deployments`, form, {
      timeout: apiConfig.uploadTimeout,
      headers: { 'Content-Type': 'multipart/form-data' },
    } as InternalAxiosRequestConfig);
  }

  static deploy(
    project: ComputeProject,
    deploymentId: number,
    regionId: number,
  ) {
    return this.post<ComputeProject>(`/${project.id}/deploy`, {
      deployment_id: deploymentId,
      region_id: regionId,
      intent_revision: project.intent_revision,
    });
  }
}
