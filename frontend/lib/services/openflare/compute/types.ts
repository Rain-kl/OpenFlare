export interface ComputeProject {
  id: number;
  name: string;
  owner_user_id: string;
  intent_revision: number;
  stopped: boolean;
  updated_at: string;
  targets?: ComputeTarget[];
}

export interface ComputeProjectList {
  search?: string;
  status?: 'configured' | 'stopped' | 'unpublished';
  sort: 'updated' | 'name' | 'created';
  offset: number;
}

export type ComputeRuntimeAction = 'start' | 'stop' | 'restart';

export interface ComputeRuntimeLog {
  deployment_id: number;
  time_ms: number;
  stream: 'stdout' | 'stderr';
  message: string;
  node_id: string;
}

export interface ComputeTarget {
  region_id: number;
  deployment_id: number;
  revision: number;
  executor_nodes?: Array<{ node_id: number }>;
}

export interface ComputeReplica {
  executor_node_id: number;
  region_id: number;
  ready_until: string | null;
  serving?: boolean;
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
