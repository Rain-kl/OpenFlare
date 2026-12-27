import { useQuery } from '@tanstack/react-query';
import { StatusService } from '@/lib/services/openflare';

export function useOpenFlareStatus(enabled = true) {
  return useQuery({
    queryKey: ['openflare', 'public-status'],
    queryFn: () => StatusService.getPublicStatus(),
    enabled,
  });
}
