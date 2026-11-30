import { useQuery } from '@tanstack/react-query';

import { NodeService } from '@/lib/services/openflare';

export function nodeObservabilityKey(nodeId: number) {
  return ['openflare', 'node-observability', nodeId] as const;
}

export function useNodeObservabilityQuery(nodeId: number) {
  return useQuery({
    queryKey: nodeObservabilityKey(nodeId),
    queryFn: () =>
      NodeService.getObservability(nodeId, { hours: 24, limit: 48 }),
    refetchInterval: 30000,
  });
}
