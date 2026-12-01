import { getApiBaseUrl } from '@/lib/services/core/config';

import { OpenFlareBaseService } from './base.service';
import type {
  NetToolsASNDetailResponse,
  NetToolsASNPrefixesResponse,
  NetToolsASNUpstreamGraphResponse,
  NetToolsASPathInput,
  NetToolsASPathResponse,
  NetToolsDNSQueryPayload,
  NetToolsDNSQueryResponse,
  NetToolsIPLookupResponse,
  NetToolsNetIntelStatusResponse,
  NetToolsPingPayload,
  NetToolsProbeTarget,
  NetToolsProbeTargetInput,
  NetToolsProbeTargetPage,
  NetToolsProbeTargetQuery,
  NetToolsProbeTargetUpdateInput,
  NetToolsProbeTaskState,
  NetToolsQualityMatrixPage,
  NetToolsQualityMatrixQuery,
  NetToolsQualityPredictInput,
  NetToolsQualityPredictResponse,
  NetToolsTracerouteHistoryPage,
  NetToolsTracerouteHistoryQuery,
  NetToolsTraceroutePayload,
  NetToolsTriggerSyncResponse,
} from './types';

export class NetworkToolsService extends OpenFlareBaseService {
  protected static override readonly basePath: string =
    '/api/v1/d/network-tools';

  static openTopology(): EventSource {
    return this.openEvents('/topology/events');
  }

  static openProbe(taskId: string): EventSource {
    return this.openEvents(`/tasks/${encodeURIComponent(taskId)}/events`);
  }

  private static openEvents(path: string): EventSource {
    const origin = getApiBaseUrl().replace(/\/$/, '');
    return new EventSource(`${origin}${this.basePath}${path}`, {
      withCredentials: true,
    });
  }

  static async diagnoseCompute(
    edgeId: number,
    executorId: number,
  ): Promise<NetToolsProbeTaskState> {
    return this.post<NetToolsProbeTaskState>('/compute-probes', {
      edge_id: edgeId,
      executor_id: executorId,
    });
  }

  static async dispatchPing(
    payload: NetToolsPingPayload,
  ): Promise<NetToolsProbeTaskState> {
    return this.post<NetToolsProbeTaskState>('/ping', payload);
  }

  static async dispatchTraceroute(
    payload: NetToolsTraceroutePayload,
  ): Promise<NetToolsProbeTaskState> {
    return this.post<NetToolsProbeTaskState>('/traceroute', payload);
  }

  static async getTask(taskId: string): Promise<NetToolsProbeTaskState> {
    return this.get<NetToolsProbeTaskState>(
      `/tasks/${encodeURIComponent(taskId)}`,
    );
  }

  static async listTracerouteHistory(
    query: NetToolsTracerouteHistoryQuery = {},
  ): Promise<NetToolsTracerouteHistoryPage> {
    return this.get<NetToolsTracerouteHistoryPage>(
      '/traceroute/history',
      query as Record<string, unknown>,
    );
  }

  static async queryDNS(
    payload: NetToolsDNSQueryPayload,
  ): Promise<NetToolsDNSQueryResponse> {
    return this.post<NetToolsDNSQueryResponse>('/dns', payload);
  }

  static async lookupIP(ipOrHost: string): Promise<NetToolsIPLookupResponse> {
    return this.get<NetToolsIPLookupResponse>('/lookup/ip', {
      ip: ipOrHost,
    });
  }

  static async lookupASN(asn: number): Promise<NetToolsASNDetailResponse> {
    return this.get<NetToolsASNDetailResponse>(`/lookup/asn/${asn}`);
  }

  static async listASNPrefixes(
    asn: number,
    query: { family?: string; p?: number; page_size?: number } = {},
  ): Promise<NetToolsASNPrefixesResponse> {
    return this.get<NetToolsASNPrefixesResponse>(
      `/lookup/asn/${asn}/prefixes`,
      query as Record<string, unknown>,
    );
  }

  static async getASNUpstreamGraph(
    asn: number,
    query: { prefix?: string; refresh?: boolean } = {},
  ): Promise<NetToolsASNUpstreamGraphResponse> {
    return this.get<NetToolsASNUpstreamGraphResponse>(
      `/lookup/asn/${asn}/upstream-graph`,
      query as Record<string, unknown>,
    );
  }

  static async traceASPath(
    payload: NetToolsASPathInput,
  ): Promise<NetToolsASPathResponse> {
    return this.post<NetToolsASPathResponse>('/as-path', payload);
  }

  static async listQualityMatrix(
    query: NetToolsQualityMatrixQuery = {},
  ): Promise<NetToolsQualityMatrixPage> {
    return this.get<NetToolsQualityMatrixPage>(
      '/quality-matrix',
      query as Record<string, unknown>,
    );
  }

  static async predictQualityMatrix(
    payload: NetToolsQualityPredictInput,
  ): Promise<NetToolsQualityPredictResponse> {
    return this.post<NetToolsQualityPredictResponse>(
      '/quality-matrix/predict',
      payload,
    );
  }

  static async listProbeTargets(
    query: NetToolsProbeTargetQuery = {},
  ): Promise<NetToolsProbeTargetPage> {
    return this.get<NetToolsProbeTargetPage>(
      '/probe-targets',
      query as Record<string, unknown>,
    );
  }

  static async createProbeTarget(
    payload: NetToolsProbeTargetInput,
  ): Promise<NetToolsProbeTarget> {
    return this.post<NetToolsProbeTarget>('/probe-targets', payload);
  }

  static async updateProbeTarget(
    id: number,
    payload: NetToolsProbeTargetUpdateInput,
  ): Promise<NetToolsProbeTarget> {
    return this.put<NetToolsProbeTarget>(`/probe-targets/${id}`, payload);
  }

  static async deleteProbeTarget(id: number): Promise<void> {
    return this.delete<void>(`/probe-targets/${id}`);
  }

  static async getNetIntelStatus(): Promise<NetToolsNetIntelStatusResponse> {
    return this.get<NetToolsNetIntelStatusResponse>('/netintel/status');
  }

  static async triggerNetIntelSync(
    force = false,
  ): Promise<NetToolsTriggerSyncResponse> {
    return this.post<NetToolsTriggerSyncResponse>('/netintel/sync', { force });
  }
}
