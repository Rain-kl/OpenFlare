import {
  type Input as ProxyRouteGeneratedInput,
  ProxyRouteGeneratedApi,
} from '../generated/proxy-route';
import type {
  CachePurgePayload,
  CachePurgeResult,
  ProxyRouteItem,
  ProxyRouteMutationPayload,
} from './types';

export class ProxyRouteService {
  static async list(): Promise<ProxyRouteItem[]> {
    return (await ProxyRouteGeneratedApi.list()) as unknown as ProxyRouteItem[];
  }

  static async getById(id: number): Promise<ProxyRouteItem> {
    return (await ProxyRouteGeneratedApi.get(id)) as unknown as ProxyRouteItem;
  }

  static async create(
    payload: ProxyRouteMutationPayload,
  ): Promise<ProxyRouteItem> {
    return (await ProxyRouteGeneratedApi.create(
      payload as unknown as ProxyRouteGeneratedInput,
    )) as unknown as ProxyRouteItem;
  }

  static async update(
    id: number,
    payload: ProxyRouteMutationPayload,
  ): Promise<ProxyRouteItem> {
    return (await ProxyRouteGeneratedApi.update(
      id,
      payload as unknown as ProxyRouteGeneratedInput,
    )) as unknown as ProxyRouteItem;
  }

  static async deleteById(id: number): Promise<void> {
    await ProxyRouteGeneratedApi.delete(id);
  }

  static async purgeCache(
    id: number,
    payload: CachePurgePayload,
  ): Promise<CachePurgeResult> {
    return (await ProxyRouteGeneratedApi.purgeCache(
      id,
      payload,
    )) as unknown as CachePurgeResult;
  }
}
