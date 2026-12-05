import { runtimeText } from '@/i18n/runtime';
import { resolveClientLocale } from '@/i18n/client';
import axios, {
  AxiosError,
  AxiosResponse,
  CancelTokenSource,
  InternalAxiosRequestConfig,
} from 'axios';
import { toast } from 'sonner';
import { apiConfig, getApiBaseUrl } from './config';
import {
  ApiErrorBase,
  ForbiddenError,
  NetworkError,
  NotFoundError,
  ServerError,
  TimeoutError,
  UnauthorizedError,
  ValidationError,
} from './errors';
import { ApiError, ApiResponse } from './types';

/**
 * API 客户端实例
 * 统一处理请求配置、响应解析和错误处理
 */
const apiClient = axios.create({
  baseURL: apiConfig.baseURL,
  timeout: apiConfig.timeout,
  withCredentials: apiConfig.withCredentials,
  // Fail fast on slash redirect loops between Next dev proxy and Gin legacy routes.
  maxRedirects: 5,
  // Gin QueryArray("hosts") expects hosts=a&hosts=b, not hosts[]=a.
  paramsSerializer: {
    indexes: null,
  },
  headers: {
    'Content-Type': 'application/json',
  },
});

/** Normalize legacy /api/* paths: strip trailing slash to avoid 308/301 loops in dev proxy. */
function normalizeApiPath(url?: string): string | undefined {
  if (!url || !url.startsWith('/api/')) {
    return url;
  }
  if (url.length > 5 && url.endsWith('/')) {
    return url.replace(/\/+$/, '');
  }
  return url;
}

/**
 * 请求取消令牌存储
 */
const cancelTokens = new Map<string, CancelTokenSource>();

/**
 * 请求缓存存储
 * 存储正在进行的请求 Promise，避免重复请求
 */
const pendingRequests = new Map<string, Promise<AxiosResponse<ApiResponse>>>();

function serializeKeyPart(value: unknown): string {
  if (value === undefined) return '';
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

/**
 * 生成请求的唯一键
 * 同时包含方法、规范化 URL、查询参数和请求体，确保去重与取消令牌键完全一致
 */
function getRequestKey(config: {
  method?: string;
  url?: string;
  params?: unknown;
  data?: unknown;
}): string {
  const method = config.method?.toUpperCase() ?? 'GET';
  const url = normalizeApiPath(config.url) ?? '';
  const paramsPart = serializeKeyPart(config.params);
  const dataPart = serializeKeyPart(config.data);
  return `${method}_${url}_${paramsPart}_${dataPart}`;
}

/**
 * 请求拦截器
 * 添加取消令牌和其他配置
 */
apiClient.interceptors.request.use(
  (config: InternalAxiosRequestConfig) => {
    // Browser must use same-origin relative URLs so Session Cookie hits Next rewrite (3010→3000).
    if (typeof window !== 'undefined') {
      config.baseURL = getApiBaseUrl();
    }
    config.url = normalizeApiPath(config.url);
    config.headers['Accept-Language'] ??= resolveClientLocale();

    const requestKey = getRequestKey(config);
    const source = axios.CancelToken.source();
    config.cancelToken = source.token;
    cancelTokens.set(requestKey, source);

    return config;
  },
  (error: unknown) => Promise.reject(error),
);

/**
 * 直接启动登录流程
 * @param currentPath - 当前路径，用于登录成功后重定向回来
 */
function initiateLogin(currentPath: string): Promise<never> {
  if (currentPath.startsWith('/login') || currentPath.startsWith('/callback')) {
    return Promise.reject(new UnauthorizedError());
  }

  if (typeof window !== 'undefined') {
    sessionStorage.setItem('redirect_after_login', currentPath);
    const loginUrl = new URL('/login', window.location.origin);
    loginUrl.searchParams.set('callbackUrl', currentPath);
    window.location.href = loginUrl.toString();
  }

  return new Promise<never>(() => {});
}

/**
 * 响应拦截器
 * 处理 API 响应和统一错误处理
 */
apiClient.interceptors.response.use(
  (response: AxiosResponse<ApiResponse>) => {
    const requestKey = getRequestKey(response.config);
    cancelTokens.delete(requestKey);
    pendingRequests.delete(requestKey);

    const resData = response.data as ApiError & ApiResponse;
    if (resData && resData.error_msg) {
      return Promise.reject(new ApiErrorBase(resData.error_msg));
    }

    return response;
  },
  (error: AxiosError<ApiError>) => {
    if (error.config) {
      const requestKey = getRequestKey(error.config);
      cancelTokens.delete(requestKey);
      pendingRequests.delete(requestKey);
    }

    /* 请求被取消时静默处理 */
    if (axios.isCancel(error)) {
      const cancelError = new Error(
        error.message || runtimeText('request_canceled_5892f9b1'),
      ) as Error & { __CANCEL__?: boolean };
      cancelError.__CANCEL__ = true;
      return Promise.reject(cancelError);
    }

    /* 401 未授权错误 */
    if (error.response?.status === 401) {
      const currentPath =
        typeof window !== 'undefined'
          ? window.location.pathname + window.location.search
          : '/';
      return initiateLogin(currentPath);
    }

    /* 403 权限不足错误 */
    if (error.response?.status === 403) {
      return Promise.reject(
        new ForbiddenError(
          error.response.data?.error_msg ||
            runtimeText(
              'insufficient_permissions_complete_verification_and_try_again_73719073',
            ),
          error.response.data?.error_code,
          error.response.data?.details,
        ),
      );
    }

    /* 404 资源未找到错误 */
    if (error.response?.status === 404) {
      return Promise.reject(
        new NotFoundError(
          error.response.data?.error_msg ||
            runtimeText('the_requested_resource_was_not_found_aecc0681'),
        ),
      );
    }

    /* 400 验证错误 */
    if (error.response?.status === 400) {
      return Promise.reject(
        new ValidationError(
          error.response.data?.error_msg ||
            runtimeText('request_parameter_validation_failed_60ef7c51'),
          error.response.data?.details,
        ),
      );
    }

    /* 429 速率限制错误 */
    if (error.response?.status === 429) {
      const retryAfter = error.response.headers?.['retry-after'];
      const message =
        error.response.data?.error_msg ||
        (retryAfter
          ? runtimeText('too_many_requests_retry_in_value0_seconds_ab5e78f1', {
              value0: retryAfter,
            })
          : runtimeText('rate_limit_retry_later'));

      toast.error(runtimeText('request_rate_limit_ad4f0f8b'), {
        description: message,
        id: 'rate-limit-error',
      });

      return Promise.reject(new ApiErrorBase(message, 'RATE_LIMITED', 429));
    }

    /* 5xx 服务器错误 */
    if (error.response && error.response.status >= 500) {
      return Promise.reject(
        new ServerError(
          error.response.data?.error_msg ||
            runtimeText('internal_server_error_try_again_later_4f0dd7e9'),
          error.response.status,
        ),
      );
    }

    /* 网络超时错误 */
    if (error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') {
      return Promise.reject(new TimeoutError());
    }

    /* 网络连接错误（ECONNREFUSED, ERR_NETWORK 等） */
    if (
      !error.response ||
      error.code === 'ECONNREFUSED' ||
      error.code === 'ERR_NETWORK' ||
      error.message?.includes('Network Error') ||
      error.message?.includes('Failed to fetch')
    ) {
      return Promise.reject(
        new NetworkError(
          runtimeText('cannot_connect_to_the_server_check_that_5551f4fc'),
        ),
      );
    }

    /* 其他后端返回的错误 */
    if (error.response?.data?.error_msg) {
      return Promise.reject(
        new ApiErrorBase(
          error.response.data.error_msg,
          error.response.data.error_code,
          error.response.status,
          error.response.data.details,
        ),
      );
    }

    /* 兜底错误 */
    return Promise.reject(
      new ApiErrorBase(
        error.message || runtimeText('network_request_failed_8407ceab'),
        undefined,
        error.response.status,
      ),
    );
  },
);

/**
 * 取消指定请求
 * @param method - 请求方法
 * @param url - 请求 URL
 */
export function cancelRequest(method: string, url: string): void {
  const prefix = `${method.toUpperCase()}_${normalizeApiPath(url) ?? ''}_`;
  for (const [key, source] of cancelTokens.entries()) {
    if (key.startsWith(prefix)) {
      source.cancel(runtimeText('request_canceled_manually_7ba622e6'));
      cancelTokens.delete(key);
    }
  }
}

/**
 * 取消所有请求
 */
export function cancelAllRequests(): void {
  cancelTokens.forEach((source) => {
    source.cancel(runtimeText('all_requests_canceled_72f8fa9a'));
  });
  cancelTokens.clear();
}

function runDedupedRequest<T>(
  requestKey: string,
  execute: () => Promise<AxiosResponse<T>>,
): Promise<AxiosResponse<T>> {
  const existing = pendingRequests.get(requestKey);
  if (existing) {
    return existing as Promise<AxiosResponse<T>>;
  }

  const promise = execute();
  pendingRequests.set(
    requestKey,
    promise as Promise<AxiosResponse<ApiResponse>>,
  );
  promise.then(
    () => pendingRequests.delete(requestKey),
    () => pendingRequests.delete(requestKey),
  );
  return promise;
}

/**
 * 包装的 API 客户端
 * 在原有 axios 实例基础上添加请求去重功能
 */
const wrappedApiClient = {
  get: <T = ApiResponse>(url: string, config?: InternalAxiosRequestConfig) =>
    runDedupedRequest<T>(
      getRequestKey({ method: 'GET', url, params: config?.params }),
      () => apiClient.get<T>(url, config),
    ),
  post: <T = ApiResponse>(
    url: string,
    data?: unknown,
    config?: InternalAxiosRequestConfig,
  ) =>
    runDedupedRequest<T>(
      getRequestKey({ method: 'POST', url, params: config?.params, data }),
      () => apiClient.post<T>(url, data, config),
    ),
  put: <T = ApiResponse>(
    url: string,
    data?: unknown,
    config?: InternalAxiosRequestConfig,
  ) =>
    runDedupedRequest<T>(
      getRequestKey({ method: 'PUT', url, params: config?.params, data }),
      () => apiClient.put<T>(url, data, config),
    ),
  patch: <T = ApiResponse>(
    url: string,
    data?: unknown,
    config?: InternalAxiosRequestConfig,
  ) =>
    runDedupedRequest<T>(
      getRequestKey({ method: 'PATCH', url, params: config?.params, data }),
      () => apiClient.patch<T>(url, data, config),
    ),
  delete: <T = ApiResponse>(url: string, config?: InternalAxiosRequestConfig) =>
    runDedupedRequest<T>(
      getRequestKey({ method: 'DELETE', url, params: config?.params }),
      () => apiClient.delete<T>(url, config),
    ),
};

export default wrappedApiClient;
