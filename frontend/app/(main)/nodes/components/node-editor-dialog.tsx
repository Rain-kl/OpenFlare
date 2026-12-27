'use client';

import { useEffect, useState } from 'react';
import { zodResolver } from '@hookform/resolvers/zod';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useForm } from 'react-hook-form';
import { z } from 'zod';

import { useSensitiveVisibility } from '@/contexts/sensitive-visibility-context';
import { ErrorInline } from '@/components/common';
import { Badge } from '@/components/ui/badge';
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
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';
import type {
  NodeItem,
  NodeMutationPayload,
  NodeTagBindingInput,
  NodeType,
} from '@/lib/services/openflare';
import { NodeTagService, nodeTagQueryKey } from '@/lib/services/openflare';

import { defaultOFCPeerListenPort } from './node-utils';

function buildNodeSchema(t: (key: string) => string) {
  return z
    .object({
      name: z.string().trim().min(1, t('editor.errName')).max(255),
      ipv4_override: z.union([z.literal(''), z.ipv4(t('invalidAddress'))]),
      ipv6_override: z.union([z.literal(''), z.ipv6(t('invalidAddress'))]),
      ip: z.string(),
      ip_manual_override: z.boolean(),
      auto_update_enabled: z.boolean(),
      ofc_peer_listen_port: z
        .string()
        .refine(
          (value) =>
            /^\d+$/.test(value) && Number(value) >= 1 && Number(value) <= 65535,
          t('editor.errOFCPeerListenPort'),
        ),
      capacity_bandwidth_mbps: z.string(),
      capacity_connections: z.string(),
      capacity_weight: z.string(),
      geo_manual_override: z.boolean(),
      geo_name: z.string(),
      geo_latitude: z.string(),
      geo_longitude: z.string(),
    })
    .superRefine((value, context) => {
      if (value.ip_manual_override && !value.ip.trim()) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['ip'],
          message: t('editor.errLockIp'),
        });
      }
    });
}

type NodeFormValues = z.infer<ReturnType<typeof buildNodeSchema>>;

const defaultForm: NodeFormValues = {
  name: '',
  ipv4_override: '',
  ipv6_override: '',
  ip: '',
  ip_manual_override: false,
  auto_update_enabled: false,
  ofc_peer_listen_port: String(defaultOFCPeerListenPort),
  capacity_bandwidth_mbps: '0',
  capacity_connections: '0',
  capacity_weight: '100',
  geo_manual_override: false,
  geo_name: '',
  geo_latitude: '',
  geo_longitude: '',
};

function buildFormValues(node: NodeItem | null): NodeFormValues {
  if (!node) return defaultForm;

  return {
    name: node.name,
    ipv4_override: node.ipv4_override ?? '',
    ipv6_override: node.ipv6_override ?? '',
    ip: node.ip,
    ip_manual_override: node.ip_manual_override,
    auto_update_enabled: node.auto_update_enabled,
    ofc_peer_listen_port: String(
      node.ofc_peer_listen_port ?? defaultOFCPeerListenPort,
    ),
    capacity_bandwidth_mbps: String(node.capacity_bandwidth_mbps ?? 0),
    capacity_connections: String(node.capacity_connections ?? 0),
    capacity_weight: String(node.capacity_weight ?? 100),
    geo_manual_override: node.geo_manual_override,
    geo_name: node.geo_name,
    geo_latitude:
      node.geo_latitude === undefined || node.geo_latitude === null
        ? ''
        : String(node.geo_latitude),
    geo_longitude:
      node.geo_longitude === undefined || node.geo_longitude === null
        ? ''
        : String(node.geo_longitude),
  };
}

function parseNonNegInt(raw: string, fallback: number): number {
  const n = Number(raw);
  return Number.isFinite(n) && n >= 0 ? Math.trunc(n) : fallback;
}

function toPayload(
  nodeType: NodeType,
  form: NodeFormValues,
  tagState: Record<string, string | undefined>,
  tagsChanged: boolean,
): NodeMutationPayload {
  const tags: NodeTagBindingInput[] = Object.entries(tagState)
    .filter(([, override]) => override !== undefined)
    .map(([id, override]) => {
      const tag_id = Number(id);
      const trimmed = (override ?? '').trim();
      if (!trimmed) return { tag_id };
      const parsed = Number(trimmed);
      return Number.isFinite(parsed) && parsed > 0
        ? { tag_id, weight_override: parsed }
        : { tag_id };
    });

  return {
    node_type: nodeType,
    ...(nodeType === 'edge_node' && {
      ofc_peer_listen_port: Number(form.ofc_peer_listen_port),
      ipv4_override: form.ipv4_override,
      ipv6_override: form.ipv6_override,
    }),
    name: form.name.trim(),
    ip: form.ip.trim(),
    ip_manual_override: form.ip_manual_override,
    auto_update_enabled: form.auto_update_enabled,
    capacity_bandwidth_mbps: parseNonNegInt(form.capacity_bandwidth_mbps, 0),
    capacity_connections: parseNonNegInt(form.capacity_connections, 0),
    capacity_weight: parseNonNegInt(form.capacity_weight, 100),
    ...(tagsChanged && { tags }),
    geo_manual_override: form.geo_manual_override,
    geo_name: form.geo_manual_override ? form.geo_name.trim() : '',
    geo_latitude:
      form.geo_manual_override && form.geo_latitude
        ? Number(form.geo_latitude)
        : null,
    geo_longitude:
      form.geo_manual_override && form.geo_longitude
        ? Number(form.geo_longitude)
        : null,
  };
}

export function NodeEditorDialog({
  open,
  node,
  nodeType = node?.node_type ?? 'edge_node',
  submitting,
  onClose,
  onSubmit,
}: {
  open: boolean;
  node: NodeItem | null;
  nodeType?: NodeType;
  submitting: boolean;
  onClose: () => void;
  onSubmit: (payload: NodeMutationPayload) => Promise<void>;
}) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const tc = useTranslations('common');
  const isCompute = nodeType === 'compute_node';
  const nodeSchema = buildNodeSchema(t);
  const form = useForm<NodeFormValues>({
    resolver: zodResolver(nodeSchema),
    defaultValues: buildFormValues(node),
  });
  const [tagState, setTagState] = useState<Record<string, string | undefined>>(
    {},
  );
  const [tagsChanged, setTagsChanged] = useState(false);

  const tagsQuery = useQuery({
    queryKey: [...nodeTagQueryKey, node?.id ?? 'current-user'],
    queryFn: () => NodeTagService.list(node?.id),
    enabled: open,
  });

  useEffect(() => {
    if (!open) return;
    form.reset(buildFormValues(node));
    const initialTags: Record<string, string | undefined> = {};
    for (const item of node?.tags ?? []) {
      initialTags[item.tag_id] =
        item.weight_override !== undefined && item.weight_override !== null
          ? String(item.weight_override)
          : '';
    }
    setTagState(initialTags);
    setTagsChanged(false);
  }, [form, node, open]);

  const { revealed } = useSensitiveVisibility();
  const [ipv4, ipv6] = form.watch(['ipv4_override', 'ipv6_override']);
  const ipManualOverride = form.watch('ip_manual_override');
  const geoManualOverride = form.watch('geo_manual_override');

  const submitForm = async (values: NodeFormValues) => {
    const visibleTags = Object.fromEntries(
      (tagsQuery.data ?? []).map((tag) => [tag.id, tagState[tag.id]]),
    );
    await onSubmit(toPayload(nodeType, values, visibleTags, tagsChanged));
  };

  const computeRegionSelected =
    isCompute &&
    tagsQuery.data?.some(
      (tag) => tag.kind === 'region' && tagState[tag.id] !== undefined,
    );

  return (
    <Dialog open={open} onOpenChange={(nextOpen) => !nextOpen && onClose()}>
      <DialogContent className='max-h-[90vh] overflow-y-auto'>
        <DialogHeader>
          <DialogTitle>
            {node
              ? t('editor.editTitle')
              : isCompute
                ? compute('createInstance')
                : t('editor.createTitle')}
          </DialogTitle>
          <DialogDescription>
            {isCompute
              ? compute('instanceEditorDescription')
              : t('editor.description')}
          </DialogDescription>
        </DialogHeader>

        <form
          className='space-y-4'
          onSubmit={form.handleSubmit(submitForm)}
          noValidate
        >
          <div className='space-y-2'>
            <Label htmlFor='node-name'>{t('editor.name')}</Label>
            <Input
              id='node-name'
              placeholder={t('editor.namePlaceholder')}
              {...form.register('name')}
            />
            {form.formState.errors.name ? (
              <p className='text-xs text-destructive'>
                {form.formState.errors.name.message}
              </p>
            ) : null}
          </div>

          {nodeType === 'edge_node' ? (
            <div className='grid gap-2'>
              {(['ipv4', 'ipv6'] as const).map((family) => {
                const field =
                  family === 'ipv4' ? 'ipv4_override' : 'ipv6_override';
                const manual = family === 'ipv4' ? ipv4 : ipv6;
                const detected = node?.[field] ? undefined : node?.[family];
                return (
                  <div key={family} className='space-y-1'>
                    <div className='flex h-6 items-center justify-between gap-2'>
                      <Label htmlFor={field}>
                        {family === 'ipv4' ? 'IPv4' : 'IPv6'}{' '}
                        <span className='text-xs font-normal text-muted-foreground'>
                          {manual
                            ? t('manual')
                            : family === 'ipv4' && node?.ipv4_probed
                              ? t('addressProbed')
                              : t('addressAuto')}
                        </span>
                      </Label>
                      {manual && (
                        <Button
                          type='button'
                          variant='ghost'
                          size='xs'
                          data-testid={field + '-reset'}
                          onClick={() =>
                            form.setValue(field, '', {
                              shouldDirty: true,
                              shouldValidate: true,
                            })
                          }
                        >
                          {t('restoreAuto')}
                        </Button>
                      )}
                    </div>
                    <Input
                      id={field}
                      data-testid={field}
                      autoComplete='off'
                      type={revealed ? 'text' : 'password'}
                      className='font-mono'
                      placeholder={
                        detected
                          ? revealed
                            ? detected
                            : '••••••'
                          : t('editor.ipPlaceholder')
                      }
                      {...form.register(field, {
                        setValueAs: (s: string) => s.trim(),
                      })}
                    />
                    {form.formState.errors[field] && (
                      <p className='text-xs text-destructive'>
                        {form.formState.errors[field]?.message}
                      </p>
                    )}
                  </div>
                );
              })}
            </div>
          ) : (
            <div className='space-y-2'>
              <Label htmlFor='node-ip'>{t('editor.ip')}</Label>
              <Input
                id='node-ip'
                placeholder={t('editor.ipPlaceholder')}
                {...form.register('ip')}
              />
              {form.formState.errors.ip ? (
                <p className='text-xs text-destructive'>
                  {form.formState.errors.ip.message}
                </p>
              ) : null}
            </div>
          )}

          {!isCompute && (
            <div className='space-y-1.5'>
              <Label htmlFor='node-ofc-port'>
                {t('editor.ofcPeerListenPort')}
              </Label>
              <Input
                id='node-ofc-port'
                type='number'
                min={1}
                max={65535}
                step={1}
                aria-describedby='node-ofc-port-detail'
                aria-invalid={!!form.formState.errors.ofc_peer_listen_port}
                {...form.register('ofc_peer_listen_port')}
              />
              <p
                id='node-ofc-port-detail'
                className={
                  form.formState.errors.ofc_peer_listen_port
                    ? 'text-xs text-destructive'
                    : 'text-xs text-muted-foreground'
                }
              >
                {form.formState.errors.ofc_peer_listen_port?.message ??
                  t('editor.ofcPeerListenPortDesc')}
              </p>
            </div>
          )}

          {!isCompute && (
            <div className='grid gap-3 sm:grid-cols-3'>
              <div className='space-y-1.5'>
                <Label htmlFor='node-cap-bw'>{t('editor.capBandwidth')}</Label>
                <Input
                  id='node-cap-bw'
                  type='number'
                  min={0}
                  step={100}
                  {...form.register('capacity_bandwidth_mbps')}
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='node-cap-conn'>{t('editor.capConns')}</Label>
                <Input
                  id='node-cap-conn'
                  type='number'
                  min={0}
                  step={1000}
                  {...form.register('capacity_connections')}
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='node-cap-weight'>{t('editor.capWeight')}</Label>
                <Input
                  id='node-cap-weight'
                  type='number'
                  min={0}
                  step={10}
                  {...form.register('capacity_weight')}
                />
              </div>
            </div>
          )}

          <div className='space-y-2 rounded-lg border border-dashed p-3'>
            <div>
              <p className='text-sm font-medium'>{t('editor.routingTags')}</p>
              <p className='text-xs text-muted-foreground'>
                {t(
                  isCompute
                    ? 'editor.computeTagsDesc'
                    : 'editor.routingTagsDesc',
                )}
              </p>
            </div>
            {node?.owner_user_id === '0' ? (
              <p className='text-xs text-muted-foreground'>
                {t('editor.unownedTagsNotice')}
              </p>
            ) : tagsQuery.isLoading ? (
              <p className='text-xs text-muted-foreground'>
                {t('tags.loading')}
              </p>
            ) : tagsQuery.isError ? (
              <ErrorInline
                message={t('tags.loadFailed')}
                onRetry={() => void tagsQuery.refetch()}
              />
            ) : (tagsQuery.data ?? []).length === 0 ? (
              <p className='text-xs text-muted-foreground'>
                {t('editor.noRoutingTags')}
              </p>
            ) : (
              <div className='space-y-2'>
                {(tagsQuery.data ?? []).map((tag) => {
                  const selected = tagState[tag.id] !== undefined;
                  return (
                    <div
                      key={tag.id}
                      className='flex items-center justify-between gap-2 rounded-md border border-dashed px-2.5 py-1.5'
                    >
                      <label className='flex cursor-pointer items-center gap-2 text-sm'>
                        <Checkbox
                          aria-label={tag.name}
                          checked={selected}
                          disabled={
                            !selected &&
                            tag.kind === 'region' &&
                            computeRegionSelected
                          }
                          onCheckedChange={(checked) => {
                            setTagsChanged(true);
                            setTagState((prev) => {
                              const next = { ...prev };
                              if (checked) {
                                next[tag.id] = prev[tag.id] ?? '';
                              } else {
                                delete next[tag.id];
                              }
                              return next;
                            });
                          }}
                        />
                        <span>{tag.name}</span>
                        <Badge
                          variant='outline'
                          className='font-mono text-[10px]'
                        >
                          {t(`tags.kinds.${tag.kind ?? 'ordinary'}`)}
                        </Badge>
                      </label>
                      {selected && !isCompute && tag.kind !== 'region' ? (
                        <Input
                          type='number'
                          step='0.1'
                          min='0.01'
                          max='100'
                          className='h-7 w-28 text-xs'
                          aria-label={t('tags.weightFor', { name: tag.name })}
                          placeholder={String(tag.default_weight)}
                          value={tagState[tag.id] ?? ''}
                          onChange={(e) => {
                            setTagsChanged(true);
                            setTagState((prev) => ({
                              ...prev,
                              [tag.id]: e.target.value,
                            }));
                          }}
                        />
                      ) : null}
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {nodeType !== 'edge_node' && (
            <div className='flex items-center justify-between rounded-lg border px-3 py-2'>
              <div>
                <p className='text-sm font-medium'>{t('editor.lockIp')}</p>
                <p className='text-xs text-muted-foreground'>
                  {t('editor.lockIpDesc')}
                </p>
              </div>
              <Switch
                checked={ipManualOverride}
                onCheckedChange={(checked) =>
                  form.setValue('ip_manual_override', checked)
                }
              />
            </div>
          )}

          {!isCompute && (
            <div className='flex items-center justify-between rounded-lg border px-3 py-2'>
              <div>
                <p className='text-sm font-medium'>{t('editor.autoUpdate')}</p>
                <p className='text-xs text-muted-foreground'>
                  {t(
                    node && !node.edge_update_supported
                      ? 'edge.updateUnsupported'
                      : 'editor.autoUpdateDesc',
                  )}
                </p>
              </div>
              <Switch
                aria-label={t('editor.autoUpdate')}
                checked={form.watch('auto_update_enabled')}
                onCheckedChange={(checked) =>
                  form.setValue('auto_update_enabled', checked)
                }
              />
            </div>
          )}

          <div className='flex items-center justify-between rounded-lg border px-3 py-2'>
            <div>
              <p className='text-sm font-medium'>{t('editor.manualGeo')}</p>
              <p className='text-xs text-muted-foreground'>
                {t('editor.manualGeoDesc')}
              </p>
            </div>
            <Switch
              checked={geoManualOverride}
              onCheckedChange={(checked) =>
                form.setValue('geo_manual_override', checked)
              }
            />
          </div>

          {geoManualOverride ? (
            <div className='grid gap-3 sm:grid-cols-3'>
              <div className='space-y-2 sm:col-span-3'>
                <Label htmlFor='geo-name'>{t('editor.geoName')}</Label>
                <Input id='geo-name' {...form.register('geo_name')} />
              </div>
              <div className='space-y-2'>
                <Label htmlFor='geo-lat'>{t('editor.latitude')}</Label>
                <Input id='geo-lat' {...form.register('geo_latitude')} />
              </div>
              <div className='space-y-2 sm:col-span-2'>
                <Label htmlFor='geo-lng'>{t('editor.longitude')}</Label>
                <Input id='geo-lng' {...form.register('geo_longitude')} />
              </div>
            </div>
          ) : null}

          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              onClick={onClose}
              disabled={submitting}
            >
              {tc('cancel')}
            </Button>
            <Button type='submit' disabled={submitting}>
              {submitting
                ? t('editor.saving')
                : node
                  ? t('editor.saveEdit')
                  : isCompute
                    ? compute('createInstance')
                    : t('editor.createAction')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
