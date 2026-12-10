import { BaseService } from '../core/base.service';
import type {
  AccessToken,
  ConfirmVersionNoticesRequest,
  CreateTokenResponse,
  PendingVersionNotices,
} from './types';

export type {
  AccessToken,
  ConfirmVersionNoticesRequest,
  CreateTokenResponse,
  PendingVersionNotices,
};

/**
 * 用户服务
 * 处理用户个人设置相关的 API 请求
 */
export class UserService extends BaseService {
  protected static readonly basePath = '/api/v1/user';

  /**
   * 获取当前用户的 AccessToken 列表
   */
  static async getAccessTokens(): Promise<AccessToken[]> {
    return this.get<AccessToken[]>('/access-tokens');
  }

  /**
   * 创建一个新的 AccessToken
   * @param name - 令牌名称
   * @param isAdmin - 是否赋予管理员权限（默认 false）
   */
  static async createAccessToken(
    name: string,
    isAdmin = false,
  ): Promise<CreateTokenResponse> {
    return this.post<CreateTokenResponse>('/access-tokens', {
      name,
      is_admin: isAdmin,
    });
  }

  /**
   * 删除一个 AccessToken
   * @param id - 令牌 ID
   */
  static async deleteAccessToken(id: number): Promise<string> {
    return this.delete<string>(`/access-tokens/${id}`);
  }

  /**
   * 轮换一个 AccessToken 密钥
   * @param id - 令牌 ID
   */
  static async rotateAccessToken(id: number): Promise<CreateTokenResponse> {
    return this.post<CreateTokenResponse>(`/access-tokens/${id}/rotate`);
  }

  /**
   * 获取当前用户待确认的版本升级或协议同意通知
   */
  static async getPendingVersionNotices(): Promise<PendingVersionNotices> {
    return this.get<PendingVersionNotices>('/version-notices/pending');
  }

  /**
   * 提交版本升级或协议同意通知确认
   */
  static async confirmVersionNotices(
    payload: ConfirmVersionNoticesRequest,
  ): Promise<void> {
    return this.post<void>('/version-notices/confirm', payload);
  }
}
