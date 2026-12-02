'use client';

import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';

import { ErrorInline } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  Field,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import {
  ComputeService,
  computeDeploymentsKey,
  computeProjectKey,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

const sources = ['upload', 'url', 'github_release'] as const;
export function DeploymentDialog({
  project,
  onClose,
}: {
  project: ComputeProject;
  onClose: () => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const client = useQueryClient();
  const [source, setSource] = useState<(typeof sources)[number]>('upload');
  const deploy = useMutation({
    mutationFn: (form: FormData) =>
      ComputeService.importDeployment(project.id, form),
    onSuccess: () => {
      void client.invalidateQueries({
        queryKey: computeProjectKey(project.id),
      });
      void client.invalidateQueries({
        queryKey: computeDeploymentsKey(project.id),
      });
      onClose();
    },
  });

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !deploy.isPending) onClose();
      }}
    >
      <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-xl'>
        <DialogHeader>
          <DialogTitle>{t('import')}</DialogTitle>
          <DialogDescription>{t('importDescription')}</DialogDescription>
        </DialogHeader>
        <form
          className='flex flex-col gap-5'
          onSubmit={(event) => {
            event.preventDefault();
            deploy.mutate(new FormData(event.currentTarget));
          }}
        >
          <FieldSet disabled={deploy.isPending}>
            <FieldLegend>{t('source')}</FieldLegend>
            <div className='flex flex-wrap gap-x-5 gap-y-2'>
              {sources.map((value) => (
                <label className='flex items-center gap-2 text-sm' key={value}>
                  <input
                    type='radio'
                    name='source'
                    value={value}
                    checked={source === value}
                    onChange={() => setSource(value)}
                  />
                  {t(value)}
                </label>
              ))}
            </div>
            <FieldGroup>
              {source === 'upload' && (
                <Field>
                  <FieldLabel htmlFor='compute-artifact'>
                    {t('file')}
                  </FieldLabel>
                  <Input
                    id='compute-artifact'
                    name='file'
                    type='file'
                    accept='.wasm,.zip'
                    required
                  />
                </Field>
              )}
              {source === 'url' && (
                <Field>
                  <FieldLabel htmlFor='compute-url'>{t('url')}</FieldLabel>
                  <Input
                    id='compute-url'
                    name='url'
                    type='url'
                    maxLength={4096}
                    required
                    placeholder='https://'
                  />
                </Field>
              )}
              {source === 'github_release' && (
                <>
                  <Field>
                    <FieldLabel htmlFor='compute-repository'>
                      {t('repository')}
                    </FieldLabel>
                    <Input
                      id='compute-repository'
                      name='repository'
                      placeholder='owner/repo'
                      required
                      maxLength={141}
                    />
                  </Field>
                  <div className='grid gap-4 sm:grid-cols-2'>
                    <Field>
                      <FieldLabel htmlFor='compute-tag'>{t('tag')}</FieldLabel>
                      <Input id='compute-tag' name='tag' maxLength={255} />
                    </Field>
                    <Field>
                      <FieldLabel htmlFor='compute-asset'>
                        {t('asset')}
                      </FieldLabel>
                      <Input
                        id='compute-asset'
                        name='asset'
                        required
                        maxLength={255}
                      />
                    </Field>
                  </div>
                </>
              )}
            </FieldGroup>
          </FieldSet>
          {deploy.isError && (
            <ErrorInline
              message={getErrorMessage(deploy.error, t('actionFailed'))}
            />
          )}
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              disabled={deploy.isPending}
              onClick={onClose}
            >
              {common('cancel')}
            </Button>
            <Button type='submit' disabled={deploy.isPending}>
              {t('import')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
