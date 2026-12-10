import { BaseService } from '@/lib/services/core';
import type {
  AppUpdateStatus,
  ConfirmUpgradeNoticesRequest,
  LogDatabaseStatus,
  PendingUpgradeNotices,
  SystemStatus,
  VersionUpgradesResponse,
} from './types';

export class AdminStatusService extends BaseService {
  protected static readonly basePath = '/api/v1/admin';

  static async getSystemStatus(): Promise<SystemStatus> {
    return this.get<SystemStatus>('/status');
  }

  static async getLogDatabaseStatus(): Promise<LogDatabaseStatus> {
    return this.get<LogDatabaseStatus>('/status/log-database');
  }

  static async getUpdateStatus(): Promise<AppUpdateStatus> {
    return this.get<AppUpdateStatus>('/update');
  }

  static async applyUpdate(): Promise<void> {
    return this.post<void>('/update/apply');
  }

  static async getVersionUpgrades(): Promise<VersionUpgradesResponse> {
    return this.get<VersionUpgradesResponse>('/update/history');
  }

  static async getPendingUpgradeNotices(): Promise<PendingUpgradeNotices> {
    return this.get<PendingUpgradeNotices>('/update/pending-notice');
  }

  static async confirmUpgradeNotices(
    payload: ConfirmUpgradeNoticesRequest,
  ): Promise<void> {
    return this.post<void>('/update/confirm-notice', payload);
  }
}
