import { describe, expect, it } from 'vitest';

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
});
