// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ChevronRight, Info, Loader2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import {
  ErrorInline,
  InboxPriorityBadge,
  LoadingStateWithBorder,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { INBOX_PRIORITIES, INBOX_PRIORITY_RANK } from '@/hooks/use-inbox';
import type { InboxPriority } from '@/lib/services/inbox';
import {
  type InboxForwardingPolicy,
  PushService,
  type UpdateInboxForwardingRequest,
} from '@/lib/services/push';
import { getErrorMessage } from '@/lib/utils';

interface DraftRouteRow {
  channelId: number;
  channelName: string;
  channelType: string;
  channelDescription: string;
  channelEnabled: boolean;
  channelMissing: boolean;
  targetRequired: boolean;
  hasDefaultTarget: boolean;
  selected: boolean;
  minPriority: InboxPriority;
  targetText: string;
}

interface ForwardingDraft {
  enabled: boolean;
  rows: DraftRouteRow[];
}

function buildDraft(policy: InboxForwardingPolicy): ForwardingDraft {
  const routeByChannel = new Map(
    policy.routes.map((route) => [route.channel_id, route]),
  );

  const rows: DraftRouteRow[] = policy.channels.map((ch) => {
    const saved = routeByChannel.get(ch.id);
    return {
      channelId: ch.id,
      channelName: ch.name,
      channelType: ch.type,
      channelDescription: ch.description,
      channelEnabled: ch.enabled,
      channelMissing: false,
      targetRequired: ch.target_required,
      hasDefaultTarget: ch.has_default_target,
      selected: Boolean(saved),
      minPriority: saved?.min_priority ?? 'P1',
      targetText: saved?.targets?.join(', ') ?? '',
    };
  });

  for (const route of policy.routes) {
    if (policy.channels.some((ch) => ch.id === route.channel_id)) continue;
    rows.push({
      channelId: route.channel_id,
      channelName: route.channel_name || `#${route.channel_id}`,
      channelType: route.channel_type,
      channelDescription: route.channel_description,
      channelEnabled: false,
      channelMissing: route.channel_missing,
      targetRequired: route.target_required,
      hasDefaultTarget: route.has_default_target,
      selected: true,
      minPriority: route.min_priority,
      targetText: route.targets.join(', '),
    });
  }

  return { enabled: policy.enabled, rows };
}

function parseTargets(raw: string): string[] {
  return raw
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);
}

function isTargetEditable(row: DraftRouteRow): boolean {
  return (
    row.targetRequired ||
    row.channelType === 'email' ||
    row.channelType === 'telegram'
  );
}

function serializeDraft(draft: ForwardingDraft): string {
  return JSON.stringify({
    enabled: draft.enabled,
    routes: draft.rows
      .filter((r) => r.selected)
      .map((r) => ({
        channel_id: r.channelId,
        min_priority: r.minPriority,
        targets: isTargetEditable(r) ? parseTargets(r.targetText) : [],
      })),
  });
}

export function InboxForwardingTab() {
  const t = useTranslations('admin.push.inboxForwarding');
  const tp = useTranslations('admin.inbox.priorities');
  const queryClient = useQueryClient();

  const policyQuery = useQuery({
    queryKey: ['admin', 'push-inbox-forwarding'],
    queryFn: () => PushService.getInboxForwarding(),
    refetchOnWindowFocus: false,
  });

  const [draft, setDraft] = useState<ForwardingDraft | null>(null);
  const [baselineKey, setBaselineKey] = useState('');
  const [previewPriority, setPreviewPriority] = useState<InboxPriority>('P1');
  const [validationError, setValidationError] = useState('');

  const draftDirtyRef = useRef(false);
  const currentKey = useMemo(
    () => (draft ? serializeDraft(draft) : ''),
    [draft],
  );
  const isDirty = Boolean(draft) && currentKey !== baselineKey;
  draftDirtyRef.current = isDirty;

  // Only hydrate draft from server data initially or when there are no unsaved edits,
  // preventing background refetches from overwriting user changes.
  useEffect(() => {
    if (!policyQuery.data) return;
    const nextDraft = buildDraft(policyQuery.data);
    const nextKey = serializeDraft(nextDraft);
    if (draftDirtyRef.current) return;
    setDraft((prev) => {
      if (prev && serializeDraft(prev) === nextKey) return prev;
      return nextDraft;
    });
    setBaselineKey(nextKey);
    setValidationError('');
  }, [policyQuery.data]);

  const saveMutation = useMutation({
    mutationFn: (payload: UpdateInboxForwardingRequest) =>
      PushService.updateInboxForwarding(payload),
    onSuccess: (updated) => {
      queryClient.setQueryData(['admin', 'push-inbox-forwarding'], updated);
      const nextDraft = buildDraft(updated);
      const nextKey = serializeDraft(nextDraft);
      setDraft(nextDraft);
      setBaselineKey(nextKey);
      setValidationError('');
      toast.success(t('saveSuccess'));
    },
    onError: (err: unknown) => {
      toast.error(getErrorMessage(err, t('saveFailed')));
    },
  });

  const matchedPreviewChannels = useMemo(() => {
    if (!draft || !draft.enabled) return [];
    const targetRank = INBOX_PRIORITY_RANK[previewPriority];
    return draft.rows
      .filter(
        (r) =>
          r.selected &&
          r.channelEnabled &&
          !r.channelMissing &&
          targetRank <= INBOX_PRIORITY_RANK[r.minPriority],
      )
      .map((r) => r.channelName);
  }, [draft, previewPriority]);

  if (policyQuery.isError) {
    return (
      <div className='pt-4'>
        <div className='rounded-xl border border-dashed p-6'>
          <ErrorInline
            message={t('loadFailed')}
            onRetry={() => void policyQuery.refetch()}
          />
        </div>
      </div>
    );
  }

  if (policyQuery.isLoading || !draft) {
    return (
      <div className='pt-4'>
        <LoadingStateWithBorder description={t('loading')} />
      </div>
    );
  }

  const updateRow = (channelId: number, patch: Partial<DraftRouteRow>) => {
    setValidationError('');
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            rows: prev.rows.map((row) =>
              row.channelId === channelId ? { ...row, ...patch } : row,
            ),
          }
        : prev,
    );
  };

  const handleDiscard = () => {
    if (!policyQuery.data) return;
    const nextDraft = buildDraft(policyQuery.data);
    setDraft(nextDraft);
    setBaselineKey(serializeDraft(nextDraft));
    setValidationError('');
  };

  const handleSave = () => {
    const selectedRows = draft.rows.filter((r) => r.selected);
    if (draft.enabled) {
      if (selectedRows.length === 0) {
        setValidationError(t('requireChannel'));
        return;
      }
      if (selectedRows.some((r) => r.channelMissing || !r.channelEnabled)) {
        setValidationError(t('unavailableSelected'));
        return;
      }
      if (
        selectedRows.some(
          (r) => r.targetRequired && parseTargets(r.targetText).length === 0,
        )
      ) {
        setValidationError(t('requireTarget'));
        return;
      }
    }

    setValidationError('');
    saveMutation.mutate({
      enabled: draft.enabled,
      routes: selectedRows.map((r) => ({
        channel_id: r.channelId,
        min_priority: r.minPriority,
        targets: isTargetEditable(r) ? parseTargets(r.targetText) : [],
      })),
    });
  };

  return (
    <div className='pt-4'>
      <div className='space-y-5 rounded-xl border border-dashed p-5 sm:p-6'>
        <div className='flex items-start justify-between gap-4'>
          <div>
            <h3 className='text-sm font-semibold'>{t('heading')}</h3>
            <p className='mt-1 text-xs text-muted-foreground'>
              {t('subheading')}
            </p>
          </div>
          <Switch
            data-testid='inbox-forwarding-enable'
            aria-label={t('enableLabel')}
            checked={draft.enabled}
            onCheckedChange={(checked) => {
              setValidationError('');
              setDraft((prev) => (prev ? { ...prev, enabled: checked } : prev));
            }}
          />
        </div>

        <fieldset
          disabled={!draft.enabled}
          aria-label={t('routesLabel')}
          className='border-t border-dashed pt-4 disabled:opacity-60'
        >
          {draft.rows.length === 0 ? (
            <p className='py-6 text-center text-xs text-muted-foreground'>
              {t('noChannels')}
            </p>
          ) : (
            <div className='divide-y divide-dashed'>
              <div className='hidden grid-cols-[1.2fr_1.1fr_1fr_1fr] gap-4 pb-2.5 text-xs font-medium text-muted-foreground md:grid'>
                <span>{t('colChannel')}</span>
                <span>{t('colTarget')}</span>
                <span>{t('colMinPriority')}</span>
                <span>{t('colRange')}</span>
              </div>

              {draft.rows.map((row) => {
                const unavailable = row.channelMissing || !row.channelEnabled;
                const matchedRange = INBOX_PRIORITIES.slice(
                  0,
                  INBOX_PRIORITY_RANK[row.minPriority] + 1,
                );
                const editableTarget = isTargetEditable(row);
                return (
                  <div
                    key={row.channelId}
                    data-testid={`forwarding-route-${row.channelId}`}
                    className='grid grid-cols-1 items-center gap-3 py-4 md:grid-cols-[1.2fr_1.1fr_1fr_1fr] md:gap-4'
                  >
                    <label className='flex cursor-pointer items-center gap-2.5 text-sm'>
                      <Checkbox
                        data-testid={`forwarding-channel-check-${row.channelId}`}
                        checked={row.selected}
                        disabled={unavailable && !row.selected}
                        onCheckedChange={(checked) =>
                          updateRow(row.channelId, {
                            selected: checked === true,
                          })
                        }
                      />
                      <span className='min-w-0 truncate font-medium'>
                        {row.channelName}
                      </span>
                      {row.channelMissing ? (
                        <Badge variant='destructive' className='text-[10px]'>
                          {t('channelDeleted')}
                        </Badge>
                      ) : !row.channelEnabled ? (
                        <Badge variant='warning' className='text-[10px]'>
                          {t('channelDisabled')}
                        </Badge>
                      ) : null}
                    </label>

                    <div>
                      {editableTarget ? (
                        <Input
                          type='text'
                          data-testid={`forwarding-target-${row.channelId}`}
                          disabled={!row.selected}
                          placeholder={
                            row.hasDefaultTarget
                              ? t('useChannelDefault')
                              : t('targetPlaceholder')
                          }
                          value={row.targetText}
                          onChange={(e) =>
                            updateRow(row.channelId, {
                              targetText: e.target.value,
                            })
                          }
                          className='h-8 text-xs'
                        />
                      ) : (
                        <span className='text-xs text-muted-foreground'>
                          {t('useChannelDefault')}
                        </span>
                      )}
                    </div>

                    <div>
                      <Select
                        disabled={!row.selected}
                        value={row.minPriority}
                        onValueChange={(value) =>
                          updateRow(row.channelId, {
                            minPriority: value as InboxPriority,
                          })
                        }
                      >
                        <SelectTrigger
                          data-testid={`forwarding-priority-${row.channelId}`}
                          aria-label={t('colMinPriority')}
                          className='h-8 text-xs'
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {INBOX_PRIORITIES.map((p) => (
                            <SelectItem key={p} value={p} className='text-xs'>
                              {t(`threshold.${p}`)}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>

                    <div className='flex flex-wrap items-center gap-1'>
                      {row.selected ? (
                        matchedRange.map((p) => (
                          <InboxPriorityBadge
                            key={p}
                            priority={p}
                            className='px-1.5 py-0 text-[10px]'
                          />
                        ))
                      ) : (
                        <span className='text-xs text-muted-foreground'>
                          {t('notSelected')}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </fieldset>

        <div className='flex items-start gap-2 text-xs text-muted-foreground'>
          <Info className='mt-0.5 size-4 shrink-0' aria-hidden='true' />
          <p>{t('overlapNotice')}</p>
        </div>

        <div
          data-testid='inbox-forwarding-preview'
          className='flex flex-wrap items-center gap-3 rounded-lg bg-muted/60 px-4 py-3 text-xs'
        >
          <span className='font-semibold'>{t('previewLabel')}</span>
          <Select
            value={previewPriority}
            onValueChange={(value) =>
              setPreviewPriority(value as InboxPriority)
            }
          >
            <SelectTrigger
              data-testid='inbox-forwarding-preview-select'
              aria-label={t('previewLabel')}
              className='h-8 w-[144px] bg-background text-xs'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {INBOX_PRIORITIES.map((p) => (
                <SelectItem key={p} value={p} className='text-xs'>
                  {p} {tp(p)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <ChevronRight
            className='size-3.5 text-muted-foreground'
            aria-hidden='true'
          />
          <span
            data-testid='inbox-forwarding-preview-result'
            className='text-foreground/90'
          >
            {matchedPreviewChannels.length > 0
              ? matchedPreviewChannels.join(', ')
              : t('previewNone')}
          </span>
        </div>

        <div className='flex flex-wrap items-center justify-between gap-3 border-t border-dashed pt-4'>
          <span
            className={
              validationError
                ? 'text-xs font-medium text-destructive'
                : 'text-xs text-muted-foreground'
            }
          >
            {validationError ||
              (isDirty
                ? t('unsavedChanges')
                : draft.enabled
                  ? t('statusEnabled')
                  : t('statusDisabled'))}
          </span>
          <div className='flex items-center gap-2'>
            <Button
              type='button'
              variant='ghost'
              size='sm'
              disabled={!isDirty || saveMutation.isPending}
              onClick={handleDiscard}
            >
              {t('discard')}
            </Button>
            <Button
              type='button'
              size='sm'
              data-testid='inbox-forwarding-save'
              disabled={!isDirty || saveMutation.isPending}
              onClick={handleSave}
            >
              {saveMutation.isPending ? (
                <Loader2 className='mr-1.5 size-3.5 animate-spin' />
              ) : null}
              {t('save')}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
