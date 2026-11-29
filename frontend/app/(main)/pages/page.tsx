'use client';

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { FileText, Plus, RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { PagesService } from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import { ProjectEditorDialog } from './components/project-editor-dialog';
import { ProjectListItem } from './components/project-list-item';
import { projectsQueryKey } from './components/pages-utils';

export default function PagesPage() {
  const t = useTranslations('pages');
  const tCommon = useTranslations('common');
  const [editorOpen, setEditorOpen] = useState(false);

  const projectsQuery = useQuery({
    queryKey: projectsQueryKey,
    queryFn: () => PagesService.listProjects(),
  });

  return (
    <PageContainer>
      <PageHeader
        icon={FileText}
        title={t('title')}
        description={t('subtitle')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => void projectsQuery.refetch()}
              disabled={projectsQuery.isFetching}
            >
              <RefreshCw
                className={`size-3.5 mr-1 ${projectsQuery.isFetching ? 'animate-spin' : ''}`}
              />
              {t('refresh')}
            </Button>
            <Button size='sm' onClick={() => setEditorOpen(true)}>
              <Plus className='size-3.5 mr-1' />
              {t('create')}
            </Button>
          </>
        }
      />

      {projectsQuery.isError ? (
        <ErrorInline
          message={getErrorMessage(projectsQuery.error, tCommon('loadFailed'))}
          onRetry={() => void projectsQuery.refetch()}
        />
      ) : null}

      <div className='space-y-3'>
        {projectsQuery.isLoading ? (
          <LoadingStateWithBorder />
        ) : (projectsQuery.data ?? []).length === 0 ? (
          <EmptyStateWithBorder
            title={t('emptyTitle')}
            description={t('emptyDesc')}
          />
        ) : (
          (projectsQuery.data ?? []).map((project) => (
            <ProjectListItem key={project.id} project={project} />
          ))
        )}
      </div>

      <ProjectEditorDialog open={editorOpen} onOpenChange={setEditorOpen} />
    </PageContainer>
  );
}
