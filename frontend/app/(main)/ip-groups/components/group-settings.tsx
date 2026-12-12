'use client';

import { useTranslations } from 'next-intl';
import { KeyValueGrid, StatusBadge } from '@/components/common';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { type WAFIPGroup } from '@/lib/services/openflare';
import { buildIPGroupPayloadFromGroup } from '@/lib/utils/ip-group';
import type { useSaveGroup } from './group-actions';

export function GroupStatus({ group }: { group: WAFIPGroup }) {
  const t = useTranslations('ipGroups');
  if (!group.enabled) return <StatusBadge>{t('disabled')}</StatusBadge>;
  if (group.type === 'manual')
    return <StatusBadge tone='success'>{t('enabled')}</StatusBadge>;
  if (group.last_sync_status === 'failed')
    return <StatusBadge tone='destructive'>{t('intel.failed')}</StatusBadge>;
  if (!group.last_synced_at || !group.last_sync_status)
    return (
      <StatusBadge tone='info'>
        {group.builtin_key === 'high_risk'
          ? t('intel.pending')
          : t('intel.waiting')}
      </StatusBadge>
    );
  return <StatusBadge tone='success'>{t('synced')}</StatusBadge>;
}

type GroupSettingsProps = {
  group: WAFIPGroup;
  save: ReturnType<typeof useSaveGroup>;
};

function BuiltinSetting({ group, save }: GroupSettingsProps) {
  const t = useTranslations('ipGroups');
  const common = useTranslations('common');
  const risk = group.builtin_key === 'high_risk';
  const label = risk ? t('intel.threshold') : t('dialog.syncInterval');
  return (
    <div className='space-y-2'>
      <form
        className='flex flex-wrap items-end gap-2'
        onSubmit={(event) => {
          event.preventDefault();
          const value = Number(new FormData(event.currentTarget).get('value'));
          const payload = buildIPGroupPayloadFromGroup(group);
          if (risk) payload.auto_config = { score_threshold: value };
          else payload.sync_interval_minutes = value;
          save.mutate({ id: group.id, payload });
        }}
      >
        <label className='text-xs font-medium'>
          {label}
          <span className='mt-1.5 flex items-center gap-2'>
            {risk && <span className='font-mono'>&gt;</span>}
            <Input
              aria-label={label}
              type='number'
              name='value'
              className='w-24 tabular-nums'
              required
              min={risk ? 0 : 1}
              max={risk ? 100 : 43200}
              step={1}
              defaultValue={
                risk
                  ? Number(group.auto_config.score_threshold)
                  : group.sync_interval_minutes
              }
            />
            {risk && <span className='text-muted-foreground'>/ 100</span>}
          </span>
        </label>
        <Button type='submit' size='sm' disabled={save.isPending}>
          {common('save')}
        </Button>
      </form>
      <p className='text-xs text-muted-foreground'>
        {risk ? t('intel.riskHint') : t('intel.feedHint')}
      </p>
      {group.builtin_key === 'cloudflare_warp' && (
        <p className='text-xs text-muted-foreground'>{t('intel.warp')}</p>
      )}
    </div>
  );
}

// Custom feed paths and query strings may carry access tokens. Only the
// authenticated editor needs the full URL; fixed provider URLs are public.
function feedSource(group: WAFIPGroup) {
  if (group.builtin_key) return group.subscription_url;
  return URL.canParse(group.subscription_url)
    ? new URL(group.subscription_url).origin
    : '—';
}

export function GroupSettings({ group, save }: GroupSettingsProps) {
  const t = useTranslations('ipGroups');
  const config = group.auto_config;
  const risk = group.builtin_key === 'high_risk';
  const rules = Array.isArray(config?.rules) ? config.rules : [];
  const interval = {
    label: t('dialog.syncInterval'),
    value: group.sync_interval_minutes,
  };
  return (
    <div className='min-w-0 space-y-3'>
      <h3 className='text-sm font-semibold'>
        {risk ? t('intel.enrollment') : t('intel.settings')}
      </h3>
      {group.builtin_key && (
        <BuiltinSetting
          group={group}
          save={save}
          key={
            group.id +
            ':' +
            group.sync_interval_minutes +
            ':' +
            config?.score_threshold
          }
        />
      )}
      {group.type === 'subscription' && (
        <>
          <KeyValueGrid
            dashed={false}
            className='gap-0 [&>div]:px-0'
            items={[
              {
                label: t('dialog.subscriptionFormat'),
                value:
                  group.subscription_format === 'json'
                    ? 'JSON'
                    : t('dialog.formatText'),
              },
              ...(group.builtin_key
                ? []
                : [
                    interval,
                    {
                      label: t('dialog.mappingRule'),
                      value: group.subscription_mapping_rule || '—',
                      mono: true,
                    },
                  ]),
              {
                label: t('dialog.subscriptionUrl'),
                value: <span className='break-all'>{feedSource(group)}</span>,
                mono: true,
                fullWidth: true,
              },
            ]}
          />
          {!group.builtin_key && (
            <p className='text-xs text-muted-foreground'>
              {t('viewDialog.subscriptionHint')}
            </p>
          )}
        </>
      )}
      {group.type === 'automatic' && !risk && (
        <>
          <KeyValueGrid
            dashed={false}
            className='gap-0 [&>div]:px-0'
            items={[
              interval,
              {
                label: t('intel.lookback'),
                value: String(
                  config.lookback ??
                    (config.lookback_minutes
                      ? config.lookback_minutes + 'm'
                      : '1h'),
                ),
              },
              {
                label: t('intel.ttl'),
                value:
                  Number(config.ttl) > 0
                    ? t('intel.seconds', { count: Number(config.ttl) })
                    : t('ban.permanent'),
              },
              { label: t('intel.rules'), value: rules.length },
            ]}
          />
          {rules.map((rule, index) => (
            <div key={index} className='space-y-1'>
              {rule.name && (
                <p className='break-all text-xs font-medium'>
                  {String(rule.name)}
                </p>
              )}
              <pre className='whitespace-pre-wrap break-all rounded-md bg-muted/40 p-2 text-xs'>
                {String(rule.expr)}
              </pre>
            </div>
          ))}
        </>
      )}
      {group.type === 'manual' && (
        <p className='text-xs text-muted-foreground'>
          {t('dialog.ipListManualHint')}
        </p>
      )}
      <p className='text-xs text-muted-foreground'>
        {t('intel.references', { count: group.referenced_by_rule_count })}
      </p>
      {group.last_sync_status === 'failed' && (
        <p role='alert' className='break-all text-xs text-destructive'>
          {group.last_sync_message}
        </p>
      )}
    </div>
  );
}
