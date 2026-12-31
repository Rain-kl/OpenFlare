import { OpenFlareBaseService } from './base.service';
import type {
  AccessLogCleanupPayload,
  AccessLogCleanupResult,
  AccessLogFilters,
  AccessLogIPAnalysis,
  AccessLogIPAnalysisFilters,
  AccessLogIPSummaryFilters,
  AccessLogIPSummaryList,
  AccessLogIPTrend,
  AccessLogIPTrendFilters,
  AccessLogList,
  IntelligenceStatus,
  IPProfileFilters,
  TemporalFilters,
  TemporalPage,
  IPProfilePage,
  IPProfileStats,
  IncidentFilters,
  IncidentPage,
  SitePosturePage,
  RequestDetail,
  RequestFilters,
  RequestPage,
  AccessLogOverview,
  AccessLogOverviewFilters,
  CacheAnalyticsFilters,
  CacheAnalyticsResponse,
  FoldedAccessLogFilters,
  FoldedAccessLogIPFilters,
  FoldedAccessLogIPList,
  FoldedAccessLogList,
} from './types';

function buildSearchParams(filters: object): Record<string, unknown> {
  const params: Record<string, unknown> = {};
  Object.entries(filters as Record<string, unknown>).forEach(([key, value]) => {
    if (value === undefined || value === null || value === '') return;
    if (Array.isArray(value)) {
      const items = value
        .map((item) => String(item).trim())
        .filter((item) => item !== '');
      if (items.length === 0) return;
      params[key] = items;
      return;
    }
    params[key] = value;
  });
  return params;
}

export class AccessLogService extends OpenFlareBaseService {
  protected static override readonly basePath: string = '/api/v1/d/access-logs';

  static assessmentTrend(
    hours: 1 | 6 | 24,
  ): Promise<{ at: string; ips: number | null }[]> {
    return this.get('/intelligence/trend', { hours });
  }

  static replayIntelligence(): Promise<void> {
    return this.post<void>('/intelligence/replay', {});
  }

  static pauseIntelligence(): Promise<void> {
    return this.post<void>('/intelligence/pause', {});
  }

  static startIntelligence(): Promise<void> {
    return this.post<void>('/intelligence/start', {});
  }

  static intelligence(): Promise<IntelligenceStatus> {
    return this.get<IntelligenceStatus>('/intelligence');
  }

  static temporal(filters: TemporalFilters): Promise<TemporalPage> {
    return this.get<TemporalPage>(
      '/temporal-evidence',
      buildSearchParams(filters),
    );
  }
  static ipProfiles(filters: IPProfileFilters): Promise<IPProfilePage> {
    return this.get<IPProfilePage>('/ip-profiles', buildSearchParams(filters));
  }
  static ipStats(
    filters: Pick<IPProfileFilters, 'waf_action'> & {
      remote_addr: string;
      hours: number;
      until: string;
    },
  ): Promise<IPProfileStats> {
    return this.get<IPProfileStats>(
      '/ip-profiles/stats',
      buildSearchParams(filters),
    );
  }

  static incidents(filters: IncidentFilters = {}): Promise<IncidentPage> {
    return this.get<IncidentPage>('/incidents', buildSearchParams(filters));
  }
  static sitePosture(
    filters: Pick<IncidentFilters, 'p' | 'page_size'> = {},
  ): Promise<SitePosturePage> {
    return this.get<SitePosturePage>(
      '/site-posture',
      buildSearchParams(filters),
    );
  }

  static searchRequests(filters: RequestFilters = {}): Promise<RequestPage> {
    return this.get<RequestPage>('/requests', buildSearchParams(filters));
  }

  static inspectDetail(requestId: string): Promise<RequestDetail> {
    return this.get<RequestDetail>(
      '/' + encodeURIComponent(requestId) + '/detail',
    );
  }

  static list(filters: AccessLogFilters = {}): Promise<AccessLogList> {
    return this.get<AccessLogList>('/', buildSearchParams(filters));
  }

  static getOverview(
    filters: AccessLogOverviewFilters = {},
  ): Promise<AccessLogOverview> {
    return this.get<AccessLogOverview>('/overview', buildSearchParams(filters));
  }

  static getCacheAnalytics(
    filters: CacheAnalyticsFilters = {},
  ): Promise<CacheAnalyticsResponse> {
    return this.get<CacheAnalyticsResponse>(
      '/cache-analytics',
      buildSearchParams(filters),
    );
  }

  static listFolds(
    filters: FoldedAccessLogFilters,
  ): Promise<FoldedAccessLogList> {
    return this.get<FoldedAccessLogList>('/folds', buildSearchParams(filters));
  }

  static listFoldIPs(
    filters: FoldedAccessLogIPFilters,
  ): Promise<FoldedAccessLogIPList> {
    return this.get<FoldedAccessLogIPList>(
      '/folds/ip-summary',
      buildSearchParams(filters),
    );
  }

  static listIPSummaries(
    filters: AccessLogIPSummaryFilters = {},
  ): Promise<AccessLogIPSummaryList> {
    return this.get<AccessLogIPSummaryList>(
      '/ip-summary',
      buildSearchParams(filters),
    );
  }

  static getIPTrend(
    filters: AccessLogIPTrendFilters,
  ): Promise<AccessLogIPTrend> {
    return this.get<AccessLogIPTrend>(
      '/ip-summary/trend',
      buildSearchParams(filters),
    );
  }

  static getIPAnalysis(
    filters: AccessLogIPAnalysisFilters,
  ): Promise<AccessLogIPAnalysis> {
    return this.get<AccessLogIPAnalysis>(
      '/ip-summary/analysis',
      buildSearchParams(filters),
    );
  }

  static cleanup(
    payload: AccessLogCleanupPayload,
  ): Promise<AccessLogCleanupResult> {
    return this.post<AccessLogCleanupResult>('/cleanup', payload);
  }
}
