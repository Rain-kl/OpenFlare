import { useState } from 'react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ConfirmDialog, ErrorInline } from '@/components/common';
import { Button } from '@/components/ui/button';
import { Field, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import { ApiErrorBase } from '@/lib/services/core/errors';
import {
  ComputeService,
  computeProjectKey,
  computeProjectsKey,
  type ComputeProject,
  type ComputeTarget,
} from '@/lib/services/openflare/compute';

import { DeploymentTargets } from '../components/deployment-targets';

export function SettingsTab({
  project,
  onEditTarget,
}: {
  project: ComputeProject;
  onEditTarget: (target: ComputeTarget) => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const router = useRouter();
  const client = useQueryClient();
  const [name, setName] = useState(project.name);
  const [confirm, setConfirm] = useState(false);
  const rename = useMutation({
    mutationFn: () => ComputeService.renameProject(project.id, name.trim()),
    onSuccess: (updated) => {
      setName(updated.name);
      client.setQueryData(computeProjectKey(project.id), updated);
      void client.invalidateQueries({
        queryKey: computeProjectsKey,
      });
      toast.success(t('applicationRenamed'));
    },
  });
  const remove = useMutation({
    mutationFn: () => ComputeService.deleteProject(project.id),
    onSuccess: () => {
      void client.invalidateQueries({
        queryKey: computeProjectsKey,
      });
      toast.success(t('applicationDeleted'));
      router.replace('/compute');
    },
  });
  const bound =
    remove.error instanceof ApiErrorBase && remove.error.statusCode === 409;

  return (
    <div className='flex flex-col gap-6'>
      <section
        aria-labelledby='compute-general-settings'
        className='flex flex-col gap-2'
      >
        <h2 id='compute-general-settings' className='text-sm font-semibold'>
          {t('generalSettings')}
        </h2>
        <form
          className='flex flex-wrap items-end gap-3 rounded-lg border border-dashed p-4'
          onSubmit={(event) => {
            event.preventDefault();
            if (
              name.trim() &&
              name.trim() !== project.name &&
              !rename.isPending
            )
              rename.mutate();
          }}
        >
          <Field className='min-w-0 sm:max-w-md'>
            <FieldLabel htmlFor='compute-settings-name'>
              {t('application')}
            </FieldLabel>
            <Input
              id='compute-settings-name'
              required
              maxLength={128}
              value={name}
              readOnly={rename.isPending}
              onChange={(event) => setName(event.target.value)}
            />
          </Field>
          <Button
            type='submit'
            size='sm'
            disabled={
              rename.isPending || !name.trim() || name.trim() === project.name
            }
          >
            {common('save')}
          </Button>
          {rename.isError && (
            <ErrorInline message={t('renameFailed')} className='w-full' />
          )}
        </form>
      </section>
      <DeploymentTargets project={project} onEditTarget={onEditTarget} />
      <section
        aria-labelledby='compute-delete-title'
        className='flex flex-col gap-2'
      >
        <h2 id='compute-delete-title' className='text-sm font-semibold'>
          {t('deleteApplication')}
        </h2>
        <div className='flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed border-destructive/40 p-4'>
          <p className='text-sm text-muted-foreground'>
            {t('deleteApplicationHint')}
          </p>
          <ConfirmDialog
            trigger={
              <Button
                variant='outline'
                size='sm'
                className='text-destructive hover:text-destructive'
                disabled={rename.isPending || remove.isSuccess}
              >
                {t('deleteApplication')}
              </Button>
            }
            open={confirm}
            onOpenChange={(open) => {
              if (remove.isPending || remove.isSuccess) return;
              if (open) remove.reset();
              setConfirm(open);
            }}
            title={t('deleteApplication')}
            description={
              <span className='wrap-anywhere'>
                {t('deleteApplicationDescription', { name: project.name })}
              </span>
            }
            confirmLabel={t('deleteApplication')}
            loading={remove.isPending || remove.isSuccess}
            disabled={bound}
            onConfirm={() => remove.mutate()}
          >
            {remove.isError && (
              <ErrorInline
                message={t(
                  bound ? 'deleteApplicationBound' : 'deleteApplicationFailed',
                )}
              />
            )}
            {bound && (
              <Button
                variant='link'
                size='sm'
                className='justify-self-start px-0'
                asChild
              >
                <Link href={`/compute/detail?id=${project.id}&tab=domains`}>
                  {t('manageDomains')}
                </Link>
              </Button>
            )}
          </ConfirmDialog>
        </div>
      </section>
    </div>
  );
}
