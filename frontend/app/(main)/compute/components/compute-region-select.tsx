'use client';

import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { ErrorInline } from '@/components/common';
import { Field, FieldLabel } from '@/components/ui/field';
import { NodeTagService, nodeTagQueryKey } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

export function ComputeRegionSelect({
  id,
  region,
  onChange,
  disabled,
}: {
  id: string;
  region: number;
  onChange: (region: number) => void;
  disabled?: boolean;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const tags = useQuery({
    queryKey: nodeTagQueryKey,
    queryFn: () => NodeTagService.list(),
  });
  return (
    <Field>
      <FieldLabel htmlFor={id}>{t('executionRegion')}</FieldLabel>
      <select
        id={id}
        className='h-9 rounded-md border bg-background px-2 text-sm'
        value={region}
        onChange={(event) => onChange(Number(event.target.value))}
        disabled={disabled}
      >
        <option value={0}>{t('mainRegion')}</option>
        {tags.data
          ?.filter((tag) => tag.kind === 'region')
          .map((tag) => (
            <option key={tag.id} value={tag.id}>
              {tag.name}
            </option>
          ))}
      </select>
      {tags.isError && (
        <ErrorInline
          message={getErrorMessage(tags.error, common('loadFailed'))}
          onRetry={() => void tags.refetch()}
        />
      )}
    </Field>
  );
}
