import { getApiBaseUrl } from '@/lib/services/core/config';
import { OpenFlareBaseService } from './base.service';
import type {
  NodeCertificateDelivery,
  NodeQuarantineInput,
  NodeQuarantineResult,
} from './types';
import type {
  NodeAgentReleaseInfo,
  NodeAgentUpdatePayload,
  NodeBootstrapToken,
  NodeFleetObservability,
  NodeFleetRange,
  NodeItem,
  NodeListQuery,
  NodeListResult,
  NodeMutationPayload,
  NodeObservability,
  NodePingRecords,
  ReleaseChannel,
} from './types';

export class NodeService extends OpenFlareBaseService {
  protected static override readonly basePath: string = '/api/v1/d/nodes';

  static async listNodes(): Promise<NodeItem[]> {
    return this.get<NodeItem[]>('/');
  }

  static async listNodePage(
    query: NodeListQuery = {},
  ): Promise<NodeListResult> {
    return this.get<NodeListResult>('/page', { ...query });
  }

  static openRuntimeLogs(id: number): EventSource {
    const origin = getApiBaseUrl().replace(/\/$/, '');
    return new EventSource(`${origin}${this.basePath}/${id}/runtime-logs`, {
      withCredentials: true,
    });
  }

  static async getNode(id: number): Promise<NodeItem> {
    return this.get<NodeItem>(`/${id}`);
  }

  static async createNode(payload: NodeMutationPayload): Promise<NodeItem> {
    return this.post<NodeItem>('/', payload);
  }

  static async updateNode(
    id: number,
    payload: NodeMutationPayload,
  ): Promise<NodeItem> {
    return this.post<NodeItem>(`/${id}/update`, payload);
  }

  static async deleteNode(id: number): Promise<void> {
    return this.post<void>(`/${id}/delete`);
  }

  static setTunnelIngressPort(id: number, port: number): Promise<void> {
    return this.put<void>(`/${id}/tunnel-ingress`, { port });
  }

  static async getBootstrapToken(): Promise<NodeBootstrapToken> {
    return this.get<NodeBootstrapToken>('/bootstrap-token');
  }

  static async rotateBootstrapToken(): Promise<NodeBootstrapToken> {
    return this.post<NodeBootstrapToken>('/bootstrap-token/rotate');
  }

  static async requestAgentUpdate(
    id: number,
    payload?: NodeAgentUpdatePayload,
  ): Promise<NodeItem> {
    return this.post<NodeItem>(`/${id}/agent-update`, payload ?? {});
  }

  static async requestForceSync(id: number): Promise<NodeItem> {
    return this.post<NodeItem>(`/${id}/force-sync`);
  }

  static async requestEdgeRestart(id: number): Promise<NodeItem> {
    return this.post<NodeItem>(`/${id}/edge-restart`);
  }

  static async getAgentRelease(
    id: number,
    channel: ReleaseChannel = 'stable',
  ): Promise<NodeAgentReleaseInfo> {
    return this.get<NodeAgentReleaseInfo>(`/${id}/agent-release`, { channel });
  }

  static async getObservability(
    id: number,
    options?: { hours?: number; limit?: number; realtime?: boolean },
  ): Promise<NodeObservability> {
    return this.get<NodeObservability>(`/${id}/observability`, {
      hours: options?.hours,
      limit: options?.limit,
      realtime: options?.realtime ? 'true' : undefined,
    });
  }

  static subscribeFleetObservability(
    range: NodeFleetRange,
    geo: string,
    handlers: {
      onData: (data: NodeFleetObservability) => void;
      onError: (reconnecting?: boolean) => void;
    },
  ): () => void {
    const query = new URLSearchParams({ range });
    if (geo) query.set('geo', geo);
    const stream = this.openEvents(`/observability/events?${query}`);
    stream.addEventListener('observability', (event: MessageEvent<string>) => {
      try {
        handlers.onData(JSON.parse(event.data) as NodeFleetObservability);
      } catch {
        handlers.onError(false);
      }
    });
    stream.addEventListener('stream-error', () => {
      handlers.onError(false);
    });
    stream.onerror = () =>
      handlers.onError(stream.readyState === EventSource.CONNECTING);
    return () => stream.close();
  }

  static subscribeNodeObservability(
    id: number,
    options: { hours?: number; limit?: number; realtime?: boolean },
    handlers: {
      onData: (data: NodeObservability) => void;
      onError: (reconnecting?: boolean) => void;
    },
  ): () => void {
    const query = new URLSearchParams();
    if (options.hours != null) query.set('hours', String(options.hours));
    if (options.limit != null) query.set('limit', String(options.limit));
    if (options.realtime) query.set('realtime', 'true');
    const suffix = query.toString() ? `?${query}` : '';
    const stream = this.openEvents(`/${id}/observability/events${suffix}`);
    stream.addEventListener(
      'node-observability',
      (event: MessageEvent<string>) => {
        try {
          handlers.onData(JSON.parse(event.data) as NodeObservability);
        } catch {
          handlers.onError(false);
        }
      },
    );
    stream.addEventListener('stream-error', () => {
      handlers.onError(false);
    });
    stream.onerror = () =>
      handlers.onError(stream.readyState === EventSource.CONNECTING);
    return () => stream.close();
  }

  static async getPingRecords(
    id: number,
    options?: { task_id?: number; hours?: number; max_points?: number },
  ): Promise<NodePingRecords> {
    return this.get<NodePingRecords>(`/${id}/ping-records`, {
      task_id: options?.task_id,
      hours: options?.hours,
      max_points: options?.max_points,
    });
  }

  static async cleanupHealthEvents(
    id: number,
  ): Promise<{ node_id: string; deleted_count: number }> {
    return this.post<{ node_id: string; deleted_count: number }>(
      `/${id}/observability/cleanup`,
    );
  }

  static async getCertificateDeliveries(
    id: number,
  ): Promise<NodeCertificateDelivery[]> {
    return this.get<NodeCertificateDelivery[]>(`/${id}/certificate-deliveries`);
  }

  static async quarantine(
    id: number,
    payload: NodeQuarantineInput,
  ): Promise<NodeQuarantineResult> {
    return this.post<NodeQuarantineResult>(`/${id}/quarantine`, payload);
  }

  static async unquarantine(id: number): Promise<NodeItem> {
    return this.post<NodeItem>(`/${id}/unquarantine`);
  }
}
