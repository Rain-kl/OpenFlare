'use client';

import Link from 'next/link';
import { useSearchParams } from 'next/navigation';
import { Suspense } from 'react';
import { useTranslations } from 'next-intl';
import { ArrowLeft } from 'lucide-react';
import { RequireAdminAuth } from '@/components/auth/require-auth';
import {
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { getErrorMessage } from '@/lib/utils';
import { useGroup } from '../components/group-actions';
import { GroupEditor } from './group-editor';

function FromQuery() {
  const t = useTranslations('ipGroups');
  const raw = useSearchParams().get('id');
  const id = Number(raw);
  const group = useGroup(id);
  const back = group.data
    ? '/ip-groups/detail?id=' + group.data.id
    : '/ip-groups';
  return (
    <PageContainer>
      <Button variant='link' size='sm' className='w-fit px-0' asChild>
        <Link href={back}>
          <ArrowLeft />
          {group.data ? t('intel.backDetail') : t('intel.back')}
        </Link>
      </Button>
      {raw === null ? (
        <GroupEditor back={back} />
      ) : group.isLoading ? (
        <LoadingStateWithBorder description={t('loading')} />
      ) : group.isError ? (
        <ErrorInline
          message={getErrorMessage(group.error, t('operationFailed'))}
          onRetry={() => group.refetch()}
        />
      ) : !group.data ? (
        <ErrorInline message={t('viewDialog.noGroup')} />
      ) : group.data.builtin_key ? (
        <ErrorInline message={t('intel.readOnly')} />
      ) : (
        <GroupEditor key={id} group={group.data} back={back} />
      )}
    </PageContainer>
  );
}
export default function GroupEditorPage() {
  return (
    <RequireAdminAuth>
      <Suspense fallback={<LoadingStateWithBorder />}>
        <FromQuery />
      </Suspense>
    </RequireAdminAuth>
  );
}
