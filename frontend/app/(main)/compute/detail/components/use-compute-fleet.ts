'use client';

import { useQueries, useQuery } from '@tanstack/react-query';

import {
  NodeService,
  NodeTagService,
  nodeTagQueryKey,
} from '@/lib/services/openflare';
import {
  ComputeService,
  computeDeploymentKey,
  computeDeploymentsKey,
  type ComputeProject,
} from '@/lib/services/openflare/compute';

import {
  computeExecutorsKey,
  useComputePages,
} from '../../components/compute-data';
import { useComputeRoutes } from '../tabs/domains-tab';
import {
  buildComputeRegionSnapshots,
  extractComputeBoundEndpoints,
  resolveComputeLiveState,
} from './compute-detail-utils';

export function useComputeFleet(
  project: ComputeProject,
  options?: { poll?: boolean },
) {
  const poll = options?.poll ?? false;
  const targets = project.targets ?? [];

  const tagsQuery = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
    enabled: targets.length > 0,
  });

  const deploymentsQuery = useComputePages(
    computeDeploymentsKey(project.id),
    (before) => ComputeService.listDeployments(project.id, before),
    poll && targets.length > 0 && !project.stopped ? 3000 : false,
  );

  const { query: routeQuery, routes } = useComputeRoutes(project.id);

  const nodesQuery = useQuery({
    queryKey: computeExecutorsKey,
    queryFn: () => NodeService.listNodes(),
    enabled: targets.length > 0,
    refetchInterval: poll && targets.length > 0 ? 10000 : false,
  });

  const history = deploymentsQuery.data?.pages.flat() ?? [];
  const missingTargetIds = [
    ...new Set(
      targets
        .map((target) => target.deployment_id)
        .filter((id) => !history.some((deployment) => deployment.id === id)),
    ),
  ];

  const targetQueries = useQueries({
    queries: missingTargetIds.map((id) => ({
      queryKey: computeDeploymentKey(project.id, id),
      queryFn: () => ComputeService.getDeployment(project.id, id),
      enabled: deploymentsQuery.data != null,
      refetchInterval: poll && !project.stopped ? 3000 : false,
    })),
  });

  const deployments = [
    ...history,
    ...targetQueries.flatMap(({ data }) => (data ? [data] : [])),
  ];

  const now = Math.max(
    deploymentsQuery.dataUpdatedAt,
    ...targetQueries.map((query) => query.dataUpdatedAt),
  );

  const regions = buildComputeRegionSnapshots({
    project,
    deployments,
    nodes: nodesQuery.data,
    nodesLoaded: nodesQuery.isSuccess,
    now,
  });

  const endpoints = extractComputeBoundEndpoints(project, routes);
  const loadingInstances =
    targets.length > 0 &&
    (nodesQuery.isPending ||
      deploymentsQuery.isPending ||
      targetQueries.some((query) => query.isLoading));

  const liveState = resolveComputeLiveState({
    project,
    regions,
    loading: loadingInstances,
  });

  const totalInstances = regions.reduce((sum, item) => sum + item.total, 0);
  const readyInstances = regions.reduce((sum, item) => sum + item.ready, 0);
  const hasPartialError =
    deploymentsQuery.isError ||
    nodesQuery.isError ||
    routeQuery.isError ||
    tagsQuery.isError ||
    targetQueries.some((query) => query.isError);

  const refetchAll = () => {
    if (targets.length > 0) {
      void deploymentsQuery.refetch();
      void tagsQuery.refetch();
      void nodesQuery.refetch();
      for (const query of targetQueries) {
        if (query.isError) void query.refetch();
      }
    } else {
      void deploymentsQuery.refetch();
    }
    void routeQuery.refetch();
  };

  return {
    targets,
    tagsQuery,
    deploymentsQuery,
    routeQuery,
    nodesQuery,
    targetQueries,
    history,
    deployments,
    routes,
    endpoints,
    regions,
    liveState,
    totalInstances,
    readyInstances,
    loadingInstances,
    hasPartialError,
    refetchAll,
  };
}

export type ComputeFleetState = ReturnType<typeof useComputeFleet>;
