import { AxiosHeaders, type InternalAxiosRequestConfig } from 'axios';
import { describe, expect, it } from 'vitest';

import apiClient from '@/lib/services/core/api-client';
import { safePrettyJson } from '@/lib/utils';
import {
  ApiErrorBase,
  ForbiddenError,
  NotFoundError,
  ServerError,
  UnauthorizedError,
  ValidationError,
  isCancelError,
} from '@/lib/services/core/errors';
import { serializeSearchParams } from '@/lib/services/core/search-params';

describe('F06 core service infrastructure', () => {
  it('serializes Gin-compatible repeated array query params and skips empty values', () => {
    expect(serializeSearchParams(undefined)).toBe('');
    expect(
      serializeSearchParams({
        hosts: ['a.example.com', '', 'b.example.com'],
        hours: 24,
        empty: '',
        nil: null,
        undef: undefined,
      }),
    ).toBe('hosts=a.example.com&hosts=b.example.com&hours=24');
  });

  it('constructs typed API errors with expected status codes and detects canceled errors', () => {
    expect(new UnauthorizedError('unauth').statusCode).toBe(401);
    expect(new ForbiddenError('forbid', 'NO_PERM').statusCode).toBe(403);
    expect(new NotFoundError('missing').statusCode).toBe(404);
    expect(new ValidationError('invalid', { field: 'name' }).statusCode).toBe(
      400,
    );
    expect(new ServerError('boom', 503).statusCode).toBe(503);
    expect(new ApiErrorBase('custom', 'CUSTOM', 418).code).toBe('CUSTOM');

    expect(isCancelError({ __CANCEL__: true })).toBe(true);
    expect(isCancelError(new Error('other'))).toBe(false);
    expect(isCancelError(null)).toBe(false);
  });

  it('rejects 409 responses as ApiErrorBase with statusCode 409', async () => {
    const adapter = async (config: InternalAxiosRequestConfig) => ({
      data: { error_msg: 'version conflict' },
      status: 409,
      statusText: 'Conflict',
      headers: {},
      config,
    });
    await expect(
      apiClient.get('/api/v1/test-conflict', {
        headers: new AxiosHeaders(),
        adapter: async (config: InternalAxiosRequestConfig) => {
          const response = await adapter(config);
          throw Object.assign(new Error('Conflict'), {
            isAxiosError: true,
            config,
            response,
          });
        },
      }),
    ).rejects.toMatchObject({
      name: 'ApiError',
      message: 'version conflict',
      statusCode: 409,
    });
    expect(
      await apiClient
        .get('/api/v1/test-conflict-instance', {
          headers: new AxiosHeaders(),
          adapter: async (config: InternalAxiosRequestConfig) => {
            const response = await adapter(config);
            throw Object.assign(new Error('Conflict'), {
              isAxiosError: true,
              config,
              response,
            });
          },
        })
        .catch((err: unknown) => err instanceof ApiErrorBase),
    ).toBe(true);
  });

  it('safePrettyJson formats valid JSON and falls back cleanly on truncated JSON', () => {
    expect(safePrettyJson('{"a":1}')).toBe('{\n  "a": 1\n}');
    expect(safePrettyJson('{"broken":')).toBe('{"broken":');
  });
});
