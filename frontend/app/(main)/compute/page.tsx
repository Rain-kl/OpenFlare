'use client';

import { useState } from 'react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Cpu, Plus } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Field, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  ComputeService,
  computeProjectKey,
  computeQueryKey,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

import { useComputePages } from './components/compute-data';

export default function ComputePage() {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const router = useRouter();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const query = useComputePages(computeQueryKey, (before) =>
    ComputeService.listProjects(before),
  );
  const projects = query.data?.pages.flat() ?? [];
  const create = useMutation({
    mutationFn: () => ComputeService.createProject(name.trim()),
    onSuccess: (project) => {
      client.setQueryData(computeProjectKey(project.id), project);
      void client.invalidateQueries({ queryKey: computeQueryKey, exact: true });
      router.push(`/compute/detail?id=${project.id}`);
    },
  });

  return (
    <PageContainer>
      <PageHeader
        icon={Cpu}
        title={t('applicationManagement')}
        actions={
          <Button
            size='sm'
            onClick={() => {
              create.reset();
              setName('');
              setOpen(true);
            }}
          >
            <Plus data-icon='inline-start' />
            {t('create')}
          </Button>
        }
      />
      {query.isError && (
        <ErrorInline
          message={getErrorMessage(query.error, common('loadFailed'))}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isLoading ? (
        <LoadingStateWithBorder />
      ) : projects.length ? (
        <DataTableFrame
          footer={
            query.hasNextPage && (
              <Button
                variant='outline'
                size='sm'
                disabled={query.isFetchingNextPage}
                onClick={() => void query.fetchNextPage()}
              >
                {t('more')}
              </Button>
            )
          }
        >
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('application')}</TableHead>
                <TableHead>{t('state')}</TableHead>
                <TableHead>{t('activeVersion')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {projects.map((project) => (
                <TableRow key={project.id}>
                  <TableCell>
                    <Link
                      className='break-all font-medium hover:underline'
                      href={`/compute/detail?id=${project.id}`}
                    >
                      {project.name}
                    </Link>
                  </TableCell>
                  <TableCell>
                    <StatusBadge
                      tone={
                        project.active_deployment_id
                          ? 'success'
                          : project.pending_deployment_id
                            ? 'warning'
                            : 'neutral'
                      }
                    >
                      {t(
                        project.active_deployment_id
                          ? 'active'
                          : project.pending_deployment_id
                            ? 'preparing'
                            : 'unpublished',
                      )}
                    </StatusBadge>
                  </TableCell>
                  <TableCell className='font-mono'>
                    {project.active_deployment_id ?? '—'}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DataTableFrame>
      ) : (
        !query.isError && (
          <EmptyStateWithBorder description={t('emptyProjects')} />
        )
      )}
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!create.isPending) setOpen(next);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('create')}</DialogTitle>
            <DialogDescription>{t('createDescription')}</DialogDescription>
          </DialogHeader>
          <form
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault();
              create.mutate();
            }}
          >
            <Field>
              <FieldLabel htmlFor='compute-project-name'>
                {t('application')}
              </FieldLabel>
              <Input
                id='compute-project-name'
                autoFocus
                required
                maxLength={128}
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </Field>
            {create.isError && (
              <ErrorInline
                message={getErrorMessage(create.error, t('actionFailed'))}
              />
            )}
            <DialogFooter>
              <Button
                type='button'
                variant='outline'
                disabled={create.isPending}
                onClick={() => setOpen(false)}
              >
                {common('cancel')}
              </Button>
              <Button type='submit' disabled={!name.trim() || create.isPending}>
                {t('create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
