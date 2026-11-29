import {
  StatusBadge,
  type StatusTone as CommonStatusTone,
} from '@/components/common';
import { cn } from '@/lib/utils';

import type { StatusTone } from './node-utils';

const toneMap: Record<StatusTone, CommonStatusTone> = {
  success: 'success',
  warning: 'warning',
  danger: 'destructive',
  info: 'info',
};

export function NodeStatusBadge({
  label,
  tone,
  className,
}: {
  label: string;
  tone: StatusTone;
  className?: string;
}) {
  return (
    <StatusBadge
      tone={toneMap[tone]}
      className={cn('rounded-full px-2 py-0 text-[10px]', className)}
    >
      {label}
    </StatusBadge>
  );
}
