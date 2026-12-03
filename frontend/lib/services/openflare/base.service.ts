import { BaseService } from '@/lib/services/core';
import { getApiBaseUrl } from '@/lib/services/core/config';

export class OpenFlareBaseService extends BaseService {
  protected static override readonly basePath: string = '/api/v1/d';

  protected static openEvents(path: string): EventSource {
    const origin = getApiBaseUrl().replace(/\/$/, '');
    return new EventSource(`${origin}${this.basePath}${path}`, {
      withCredentials: true,
    });
  }
}
