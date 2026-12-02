import type { NodeType } from '../types';

export interface ComputeProject {
  id: number;
  name: string;
  active_deployment_id: number | null;
  pending_deployment_id: number | null;
  intent_revision: number;
  targets?: Array<{
    region_id: number;
    deployment_id: number;
    revision: number;
  }>;
}

export interface ComputeReplica {
  executor_node_id: number;
  ready_until: string | null;
  reserved_until?: string | null;
  region_id?: number;
  serving?: boolean;
}

export interface ComputePlacement {
  node_type: NodeType;
  network_group?: string;
  min_affinity_cores?: number;
  min_effective_cpu_millis?: number;
  min_memory_available_bytes?: number;
  min_temporary_free_bytes?: number;
  min_coremark_score?: number;
  replicas?: number;
  min_ready?: number;
  executor_node_ids?: number[];
}

export interface ComputeCapacity {
  runtime: string;
  architecture: string;
  affinity_cores: number;
  effective_cpu_millis: number;
  memory_limit_bytes: number;
  memory_available_bytes: number;
  temporary_free_bytes: number;
  invocation_slots: number;
  free_invocation_slots: number;
  deployment_slots: number;
  free_deployment_slots: number;
  benchmark?: { iterations_per_second: number };
}

export interface ComputeDeployment {
  id: number;
  package_retired?: boolean;
  runtime: string;
  source: 'upload' | 'url' | 'github_release';
  source_ref: string;
  package_size: number;
  package_sha256: string;
  executor_node_id: number;
  placement?: ComputePlacement;
  replicas?: ComputeReplica[];
  created_at: string;
}

export interface ComputeMetricBucket {
  bucket_epoch: number;
  executions: number;
  failures: number;
  cancelled: number;
  cpu_micros: number;
  elapsed_micros: number;
}
