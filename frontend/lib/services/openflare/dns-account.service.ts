import { AxiosHeaders } from 'axios';

import { OpenFlareBaseService } from './base.service';
import type { DnsAccountItem, DnsAccountMutationPayload } from './types';

export const dnsAccountsQueryKey = ['openflare', 'dns-accounts'] as const;

export class DnsAccountService extends OpenFlareBaseService {
  protected static override readonly basePath: string =
    '/api/v1/d/dns-accounts';

  static async list(): Promise<DnsAccountItem[]> {
    return this.get<DnsAccountItem[]>('/');
  }

  static listDomains(id: number, signal: AbortSignal): Promise<string[]> {
    return this.get<string[]>(`/${id}/domains`, undefined, {
      headers: new AxiosHeaders(),
      signal,
      timeout: 25_000,
    });
  }

  static async create(
    payload: DnsAccountMutationPayload,
  ): Promise<DnsAccountItem> {
    return this.post<DnsAccountItem>('/', payload);
  }

  static async update(
    id: number,
    payload: DnsAccountMutationPayload,
  ): Promise<DnsAccountItem> {
    return this.post<DnsAccountItem>(`/${id}/update`, payload);
  }

  static refresh(id: number): Promise<DnsAccountItem> {
    return this.post<DnsAccountItem>(`/${id}/refresh`);
  }

  static async deleteById(id: number): Promise<void> {
    return this.post<void>(`/${id}/delete`);
  }
}
