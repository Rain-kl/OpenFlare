import { useInfiniteQuery } from '@tanstack/react-query';
import type { QueryKey } from '@tanstack/react-query';

import { computePageSize } from '@/lib/services/openflare/compute';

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
