import { OpenFlareBaseService } from './base.service';
import type {
  ReleaseChannel,
  TunnelBinaryUpdateInput,
  TunnelDeployView,
  TunnelDetailView,
  TunnelInput,
  TunnelRelayView,
  TunnelReleaseInfo,
  TunnelServiceInput,
  TunnelServiceView,
  TunnelTopologyView,
  TunnelView,
} from './types';

export const tunnelQueryKey = ['openflare', 'tunnels'] as const;

export class TunnelService extends OpenFlareBaseService {
  protected static override readonly basePath: string = '/api/v1/d';

  static async listRelays(): Promise<TunnelRelayView[]> {
    return this.get<TunnelRelayView[]>('/tunnel-relays');
  }

  // ==================== Tunnels ====================

  static async listTunnels(): Promise<TunnelView[]> {
    return this.get<TunnelView[]>('/tunnels');
  }

  static async getTopology(): Promise<TunnelTopologyView> {
    return this.get<TunnelTopologyView>('/tunnels/topology');
  }

  static async getRelease(
    channel: ReleaseChannel = 'stable',
  ): Promise<TunnelReleaseInfo> {
    return this.get<TunnelReleaseInfo>('/tunnels/release', { channel });
  }

  static async getTunnel(id: number): Promise<TunnelDetailView> {
    return this.get<TunnelDetailView>(`/tunnels/${id}`);
  }

  static async getTunnelDeploy(id: number): Promise<TunnelDeployView> {
    return this.get<TunnelDeployView>(`/tunnels/${id}/deploy`);
  }

  static async createTunnel(payload: TunnelInput): Promise<TunnelDeployView> {
    return this.post<TunnelDeployView>('/tunnels', payload);
  }

  static async updateTunnel(
    id: number,
    payload: TunnelInput,
  ): Promise<TunnelView> {
    return this.post<TunnelView>(`/tunnels/${id}/update`, payload);
  }

  static async deleteTunnel(id: number): Promise<void> {
    return this.post<void>(`/tunnels/${id}/delete`);
  }

  static async rotateTunnelToken(id: number): Promise<TunnelDeployView> {
    return this.post<TunnelDeployView>(`/tunnels/${id}/rotate-token`);
  }

  static async quarantineTunnel(
    id: number,
    reason?: string,
  ): Promise<TunnelView> {
    return this.post<TunnelView>(`/tunnels/${id}/quarantine`, {
      reason: reason ?? '',
    });
  }

  static async unquarantineTunnel(id: number): Promise<TunnelDeployView> {
    return this.post<TunnelDeployView>(`/tunnels/${id}/unquarantine`);
  }

  static async requestTunnelBinaryUpdate(
    id: number,
    payload: TunnelBinaryUpdateInput = {},
  ): Promise<TunnelView> {
    return this.post<TunnelView>(`/tunnels/${id}/update-binary`, payload);
  }

  static async revokeConnector(
    tunnelId: number,
    connectorId: string,
  ): Promise<void> {
    return this.post<void>(
      `/tunnels/${tunnelId}/connectors/${encodeURIComponent(connectorId)}/revoke`,
    );
  }

  static async createService(
    tunnelId: number,
    payload: TunnelServiceInput,
  ): Promise<TunnelServiceView> {
    return this.post<TunnelServiceView>(
      `/tunnels/${tunnelId}/services`,
      payload,
    );
  }

  static async updateService(
    tunnelId: number,
    serviceId: number,
    payload: TunnelServiceInput,
  ): Promise<TunnelServiceView> {
    return this.post<TunnelServiceView>(
      `/tunnels/${tunnelId}/services/${serviceId}/update`,
      payload,
    );
  }

  static async deleteService(
    tunnelId: number,
    serviceId: number,
  ): Promise<void> {
    return this.post<void>(`/tunnels/${tunnelId}/services/${serviceId}/delete`);
  }
}
