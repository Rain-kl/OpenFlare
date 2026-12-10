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
