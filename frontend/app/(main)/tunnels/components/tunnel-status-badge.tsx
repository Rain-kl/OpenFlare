'use client';

import {
  StatusBadge,
  type StatusTone as CommonStatusTone,
} from '@/components/common';

import type { TunnelStatusTone } from './tunnel-utils';

const toneMap: Record<TunnelStatusTone, CommonStatusTone> = {
  success: 'success',
  warning: 'warning',
  danger: 'destructive',
  info: 'info',
};

export function TunnelStatusBadge({
  label,
  tone = 'info',
}: {
  label: string;
  tone?: TunnelStatusTone;
}) {
  return <StatusBadge tone={toneMap[tone]}>{label}</StatusBadge>;
}
