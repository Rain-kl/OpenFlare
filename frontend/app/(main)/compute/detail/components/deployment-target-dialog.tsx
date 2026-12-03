import { useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  EmptyStateWithBorder,
  ErrorInline,
  LoadingStateWithBorder,
  SearchInput,
  StatusBadge,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Spinner } from '@/components/ui/spinner';
import { ApiErrorBase } from '@/lib/services/core/errors';
import { NodeService } from '@/lib/services/openflare';
import {
  ComputeService,
  computeProjectKey,
  computeQueryKey,
  type ComputeProject,
} from '@/lib/services/openflare/compute';

import {
  computeExecutorsKey,
  isExecutorInRegion,
} from '../../components/compute-data';
import { ComputeRegionSelect } from '../../components/compute-region-select';

export interface DeploymentTargetEdit {
  deploymentId: number;
  regionId?: number;
}

export function DeploymentTargetDialog({
  project,
  edit,
  onClose,
}: {
  project: ComputeProject;
  edit: DeploymentTargetEdit;
  onClose: () => void;
}) {
  const t = useTranslations('compute');
  const common = useTranslations('common');
  const nodeStatus = useTranslations('nodes.status');
  const client = useQueryClient();
  const previousFocus = useRef<HTMLElement | null>(null);
  const [revision] = useState(project.intent_revision);
  const targetNodeIds = (id: number) =>
    project.targets
      ?.find((target) => target.region_id === id)
      ?.executor_nodes?.map(({ node_id }) => node_id) ?? [];
  const [region, setRegion] = useState(
    edit.regionId ??
      (project.targets?.length === 1 ? project.targets[0].region_id : 0),
  );
  const initial = targetNodeIds(region);
  const [manual, setManual] = useState(initial.length > 0);
  const [selected, setSelected] = useState(initial);
  const [search, setSearch] = useState('');
  const settings = edit.regionId !== undefined;
  const nodes = useQuery({
    queryKey: computeExecutorsKey,
    queryFn: () => NodeService.listNodes(),
    enabled: manual,
  });
  const deploy = useMutation({
    mutationFn: () =>
      ComputeService.deploy(
        { ...project, intent_revision: revision },
        edit.deploymentId,
        region,
        manual ? selected : [],
      ),
    onSuccess: (updated) => {
      client.setQueryData(computeProjectKey(project.id), updated);
      void client.invalidateQueries({ queryKey: computeQueryKey });
      toast.success(
        t(settings ? 'deploymentTargetSaved' : 'deploymentSubmitted'),
      );
      onClose();
    },
    onError: () => {
      void client.invalidateQueries({
        queryKey: computeProjectKey(project.id),
      });
      void client.invalidateQueries({ queryKey: computeExecutorsKey });
    },
  });
  const candidates = (nodes.data ?? []).filter((node) =>
    isExecutorInRegion(node, project.owner_user_id, region),
  );
  const available = new Set(candidates.map((node) => node.id));
  const unavailable = selected.filter((id) => !available.has(id));
  const needle = search.trim().toLocaleLowerCase();
  const visible = candidates.filter((node) =>
    `${node.name} ${node.node_id} ${node.ip}`
      .toLocaleLowerCase()
      .includes(needle),
  );
  const stale =
    project.intent_revision !== revision ||
    (deploy.error instanceof ApiErrorBase && deploy.error.statusCode === 409);
  const waiting = deploy.isPending;
  const dirty = manual
    ? initial.length !== selected.length ||
      initial.some((id) => !selected.includes(id))
    : initial.length > 0;
  const blocked =
    waiting ||
    stale ||
    (settings && !dirty) ||
    (manual &&
      (!nodes.isSuccess || !selected.length || unavailable.length > 0));

  function toggle(id: number) {
    deploy.reset();
    setSelected((ids) =>
      ids.includes(id) ? ids.filter((item) => item !== id) : [...ids, id],
    );
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !waiting) onClose();
      }}
    >
      <DialogContent
        showCloseButton={!waiting}
        onOpenAutoFocus={() => {
          previousFocus.current =
            document.activeElement instanceof HTMLElement
              ? document.activeElement
              : null;
        }}
        onCloseAutoFocus={(event) => {
          if (previousFocus.current?.isConnected) {
            event.preventDefault();
            previousFocus.current.focus();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>
            {t(settings ? 'deploymentTargetSettings' : 'deployPackage')}
          </DialogTitle>
          <DialogDescription>
            {t('deployPackageDescription', { version: edit.deploymentId })}
          </DialogDescription>
        </DialogHeader>
        <form
          className='flex flex-col gap-4'
          onSubmit={(event) => {
            event.preventDefault();
            if (!blocked) deploy.mutate();
          }}
        >
          <ComputeRegionSelect
            id='compute-deploy-region'
            region={region}
            onChange={(next) => {
              const ids = targetNodeIds(next);
              deploy.reset();
              setRegion(next);
              setSelected(ids);
              setManual(ids.length > 0);
              setSearch('');
            }}
            disabled={settings || waiting || stale}
          />
          <fieldset
            className='flex min-w-0 flex-col gap-3'
            disabled={waiting || stale}
          >
            <legend className='mb-2 text-sm font-medium'>
              {t('executor')}
            </legend>
            <div className='flex flex-wrap gap-x-5 gap-y-2'>
              {([false, true] as const).map((choice) => (
                <label
                  key={String(choice)}
                  className='flex items-center gap-2 text-sm'
                >
                  <input
                    type='radio'
                    name='compute-target-mode'
                    className='size-4 accent-primary'
                    checked={manual === choice}
                    onChange={() => {
                      deploy.reset();
                      setManual(choice);
                    }}
                  />
                  {t(choice ? 'selectExecutors' : 'allRegionExecutors')}
                </label>
              ))}
            </div>
            {manual && (
              <>
                <p className='text-sm text-muted-foreground'>
                  {t('selectedExecutorsHint')}
                </p>
                {nodes.isPending ? (
                  <LoadingStateWithBorder />
                ) : nodes.isError ? (
                  <ErrorInline
                    message={common('loadFailed')}
                    onRetry={() => void nodes.refetch()}
                  />
                ) : (
                  <>
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <SearchInput
                        value={search}
                        onValueChange={setSearch}
                        aria-label={t('searchExecutors')}
                        placeholder={t('searchExecutors')}
                        disabled={waiting || stale}
                      />
                      <span
                        aria-live='polite'
                        className='text-sm text-muted-foreground'
                      >
                        {t('selectedExecutorsCount', {
                          count: selected.length,
                        })}
                      </span>
                    </div>
                    {unavailable.length > 0 && (
                      <div className='flex flex-col gap-1'>
                        <p className='text-sm text-muted-foreground'>
                          {t('unavailableSelection')}
                        </p>
                        {unavailable.map((id) => (
                          <label
                            key={id}
                            className='flex min-h-8 items-center gap-2 text-sm'
                          >
                            <Checkbox
                              checked
                              onCheckedChange={() => toggle(id)}
                              disabled={waiting || stale}
                            />
                            <span>
                              {nodes.data.find((node) => node.id === id)
                                ?.name ?? `#${id}`}
                            </span>
                          </label>
                        ))}
                      </div>
                    )}
                    {visible.length ? (
                      <div className='max-h-48 overflow-y-auto rounded-md border border-dashed'>
                        {visible.map((node) => (
                          <label
                            key={node.id}
                            className='flex min-h-10 items-center gap-3 border-b border-dashed px-3 py-1.5 text-sm last:border-b-0 hover:bg-muted/40'
                          >
                            <Checkbox
                              checked={selected.includes(node.id)}
                              disabled={
                                waiting ||
                                stale ||
                                (selected.length >= 256 &&
                                  !selected.includes(node.id))
                              }
                              onCheckedChange={() => toggle(node.id)}
                            />
                            <span className='min-w-0 flex-1 wrap-anywhere'>
                              {node.name}
                              <span className='block font-mono text-xs text-muted-foreground'>
                                {node.node_id}
                              </span>
                            </span>
                            <StatusBadge
                              tone={
                                node.status === 'online' ? 'success' : 'neutral'
                              }
                            >
                              {nodeStatus(node.status)}
                            </StatusBadge>
                          </label>
                        ))}
                      </div>
                    ) : (
                      <EmptyStateWithBorder
                        compact
                        description={t(
                          candidates.length
                            ? 'noMatchingExecutors'
                            : 'noExecutors',
                        )}
                      />
                    )}
                  </>
                )}
              </>
            )}
          </fieldset>
          {stale ? (
            <ErrorInline message={t('targetChanged')} />
          ) : deploy.isError ? (
            <ErrorInline message={t('targetSaveFailed')} />
          ) : null}
          <DialogFooter>
            <Button
              variant='outline'
              type='button'
              disabled={waiting}
              onClick={onClose}
            >
              {common('cancel')}
            </Button>
            <Button type='submit' disabled={blocked}>
              {waiting && <Spinner data-icon='inline-start' aria-hidden />}
              {settings ? common('save') : t('deployPackage')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
