export interface AccessToken {
  id: number;
  user_id: number;
  name: string;
  masked_token: string;
  is_admin: boolean;
  created_at: string;
  updated_at: string;
}

export interface CreateTokenResponse {
  token: string;
  record: AccessToken;
}

export type VersionNoticeKind = 'upgrade' | 'consent' | 'silent';

export type VersionNoticeScope = 'admin' | 'all_users';

export interface VersionNoticeItem {
  version: string;
  title: string;
  summary: string;
  notice_kind: VersionNoticeKind;
  notice_scope: VersionNoticeScope;
  require_consent: boolean;
  applied_at?: string;
}

export interface PendingVersionNotices {
  current_version: string;
  from_version: string;
  notices: VersionNoticeItem[];
}

export interface ConfirmVersionNoticesRequest {
  versions: string[];
  accepted: boolean;
}
