'use client';

import { useState } from 'react';
import Link from 'next/link';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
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
import { NodeService } from '@/lib/services/openflare';
import {
  ComputeService,
  computeDeploymentsKey,
  computeProjectKey,
  type ComputePlacement,
  type ComputeProject,
} from '@/lib/services/openflare/compute';
import { getErrorMessage } from '@/lib/utils';

const sources = ['upload', 'url', 'github_release'] as const;
const thresholds = [
  ['min_affinity_cores', 'cores', 1],
  ['min_effective_cpu_millis', 'cpuMillis', 1],
  ['min_memory_available_bytes', 'memoryMiB', 1048576],
  ['min_temporary_free_bytes', 'diskMiB', 1048576],
  ['min_coremark_score', 'coremark', 1],
] as const;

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
  const [placement, setPlacement] = useState<
    'fixed' | 'replicas' | 'conditions'
  >('fixed');
  const [selected, setSelected] = useState<number[]>([]);
  const [nodeType, setNodeType] =
    useState<ComputePlacement['node_type']>('compute_node');
  const [minReady, setMinReady] = useState(1);
  const [replicas, setReplicas] = useState(1);
  const nodes = useQuery({
    queryKey: ['openflare', 'compute-executors'],
    queryFn: () => NodeService.listNodes(),
  });
  const executors =
    nodes.data?.filter(
      (node) =>
        node.status !== 'quarantined' &&
        (node.compute_capacity || node.node_type === 'compute_node'),
    ) ?? [];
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
            const form = new FormData(event.currentTarget);
            if (placement === 'conditions') {
              const policy: ComputePlacement = { node_type: nodeType };
              for (const [key, , scale] of thresholds) {
                const value = Number(form.get(key));
                if (value > 0) policy[key] = Math.round(value * scale);
                form.delete(key);
              }
              const network = String(form.get('network_group') ?? '').trim();
              if (network) policy.network_group = network;
              form.delete('network_group');
              if (nodeType === 'compute_node') {
                policy.replicas = replicas;
                policy.min_ready = minReady;
              }
              form.set('placement', JSON.stringify(policy));
            }
            if (placement === 'replicas') {
              const policy: ComputePlacement = {
                node_type: 'compute_node',
                executor_node_ids: selected,
              };
              form.set('placement', JSON.stringify(policy));
            }
            deploy.mutate(form);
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
          <FieldSet disabled={deploy.isPending}>
            <FieldLegend>{t('placement')}</FieldLegend>
            <div className='flex flex-wrap gap-x-5 gap-y-2'>
              {(['fixed', 'replicas', 'conditions'] as const).map((mode) => (
                <label key={mode} className='flex items-center gap-2 text-sm'>
                  <input
                    type='radio'
                    name='placement_mode'
                    checked={placement === mode}
                    onChange={() => setPlacement(mode)}
                  />
                  {t(mode === 'replicas' ? 'selectExecutors' : mode)}
                </label>
              ))}
            </div>
            {placement === 'fixed' ? (
              <Field>
                <FieldLabel htmlFor='compute-executor'>
                  {t('executor')}
                </FieldLabel>
                <select
                  id='compute-executor'
                  name='executor_node_id'
                  required
                  className='h-9 rounded-md border bg-background px-2 text-sm'
                  defaultValue=''
                >
                  <option value='' disabled>
                    {t('selectNode')}
                  </option>
                  {executors.map((node) => (
                    <option key={node.id} value={node.id}>
                      {node.name} · {node.network_group || node.node_id}
                    </option>
                  ))}
                </select>
              </Field>
            ) : placement === 'replicas' ? (
              <Field>
                <div className='flex max-h-44 flex-col gap-2 overflow-y-auto rounded-lg border border-dashed p-3'>
                  {executors
                    .filter((node) => node.node_type === 'compute_node')
                    .map((node) => (
                      <label
                        key={node.id}
                        className='flex items-center gap-2 break-all text-sm'
                      >
                        <input
                          type='checkbox'
                          checked={selected.includes(node.id)}
                          disabled={
                            selected.length === 4 && !selected.includes(node.id)
                          }
                          onChange={(event) =>
                            setSelected(
                              event.target.checked
                                ? [...selected, node.id]
                                : selected.filter((id) => id !== node.id),
                            )
                          }
                        />
                        {node.name}
                      </label>
                    ))}
                </div>
              </Field>
            ) : (
              <FieldGroup>
                <div className='grid gap-4 sm:grid-cols-2'>
                  <Field>
                    <FieldLabel htmlFor='compute-node-type'>
                      {t('nodeType')}
                    </FieldLabel>
                    <select
                      id='compute-node-type'
                      className='h-9 rounded-md border bg-background px-2 text-sm'
                      value={nodeType}
                      onChange={(event) =>
                        setNodeType(
                          event.target.value === 'edge_node'
                            ? 'edge_node'
                            : 'compute_node',
                        )
                      }
                    >
                      <option value='compute_node'>{t('standalone')}</option>
                      <option value='edge_node'>{t('edge')}</option>
                    </select>
                  </Field>
                  <Field>
                    <FieldLabel htmlFor='compute-network'>
                      {t('networkGroup')}
                    </FieldLabel>
                    <Input
                      id='compute-network'
                      name='network_group'
                      maxLength={64}
                    />
                  </Field>
                  {thresholds.map(([key, label]) => (
                    <Field key={key}>
                      <FieldLabel htmlFor={key}>{t(label)}</FieldLabel>
                      <Input
                        id={key}
                        name={key}
                        type='number'
                        min={0}
                        step={1}
                      />
                    </Field>
                  ))}
                  {nodeType === 'compute_node' && (
                    <>
                      <Field>
                        <FieldLabel htmlFor='compute-replicas'>
                          {t('replicas')}
                        </FieldLabel>
                        <Input
                          id='compute-replicas'
                          type='number'
                          min={1}
                          max={4}
                          required
                          value={replicas || ''}
                          onChange={(event) => {
                            const count = Number(event.target.value);
                            setReplicas(count);
                            setMinReady(Math.max(1, Math.min(minReady, count)));
                          }}
                        />
                      </Field>
                      <Field>
                        <FieldLabel htmlFor='compute-min-ready'>
                          {t('minReady')}
                        </FieldLabel>
                        <Input
                          id='compute-min-ready'
                          type='number'
                          min={1}
                          max={replicas || 1}
                          required
                          value={minReady || ''}
                          onChange={(event) =>
                            setMinReady(Number(event.target.value))
                          }
                        />
                      </Field>
                    </>
                  )}
                </div>
              </FieldGroup>
            )}
            {placement !== 'conditions' && nodes.isError && (
              <ErrorInline
                message={getErrorMessage(nodes.error, common('loadFailed'))}
                onRetry={() => void nodes.refetch()}
              />
            )}
            {placement !== 'conditions' && nodes.isPending && (
              <p className='text-xs text-muted-foreground'>
                {common('loading')}
              </p>
            )}
            {placement !== 'conditions' &&
              nodes.isSuccess &&
              !executors.some(
                (node) =>
                  placement === 'fixed' || node.node_type === 'compute_node',
              ) && (
                <p className='text-xs text-muted-foreground'>
                  {t('noExecutors')}{' '}
                  <Link href='/nodes' className='underline'>
                    {t('registeredNodes')}
                  </Link>
                </p>
              )}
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
            <Button
              type='submit'
              disabled={
                deploy.isPending ||
                (placement === 'replicas' && !selected.length)
              }
            >
              {t('import')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
