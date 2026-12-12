import { runtimeText } from '@/i18n/runtime';
import { getErrorMessage as resolveErrorMessage } from '@/lib/utils';

export function getErrorMessage(error: unknown, fallback?: string) {
  return resolveErrorMessage(
    error,
    fallback ?? runtimeText('operation_failed_0c3b4cf7'),
  );
}
