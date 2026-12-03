import { useInfiniteQuery } from '@tanstack/react-query';
import type { QueryKey } from '@tanstack/react-query';

import type { NodeItem } from '@/lib/services/openflare';
import { computePageSize } from '@/lib/services/openflare/compute';

export const computeExecutorsKey = ['openflare', 'compute-executors'] as const;

export function isExecutorInRegion(
  node: NodeItem,
  owner: string,
  region: number,
) {
  return (
    node.compute_target_executor === true &&
    node.owner_user_id === owner &&
    (node.tags?.find((tag) => tag.kind === 'region')?.tag_id ?? 0) === region
  );
}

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
