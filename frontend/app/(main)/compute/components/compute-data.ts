import { useInfiniteQuery } from '@tanstack/react-query';
import type { QueryKey } from '@tanstack/react-query';

import {
  computePageSize,
  type ComputeDeployment,
  type ComputeProject,
} from '@/lib/services/openflare/compute';

export function useComputePages<T extends { id: number }>(
  queryKey: QueryKey,
  load: (before: number) => Promise<T[]>,
  refetchInterval?: number | false,
) {
  return useInfiniteQuery({
    queryKey,
    initialPageParam: 0,
    queryFn: ({ pageParam }) => load(pageParam),
    getNextPageParam: (page) =>
      page.length === computePageSize ? page.at(-1)?.id : undefined,
    refetchInterval,
  });
}

export function deploymentStatus(
  project: ComputeProject,
  deployment: ComputeDeployment,
  now: number,
) {
  const ready =
    deployment.replicas?.filter(
      (replica) => replica.ready_until && Date.parse(replica.ready_until) > now,
    ).length ?? 0;
  const required =
    deployment.placement?.min_ready || deployment.replicas?.length || 1;
  if (project.active_deployment_id === deployment.id)
    return { state: 'active', ready, required } as const;
  if (project.pending_deployment_id !== deployment.id)
    return { state: 'stored', ready, required } as const;
  if (ready >= required) return { state: 'ready', ready, required } as const;
  const expired = deployment.replicas?.some(
    (replica) =>
      replica.reserved_until && Date.parse(replica.reserved_until) <= now,
  );
  return { state: expired ? 'expired' : 'preparing', ready, required } as const;
}
