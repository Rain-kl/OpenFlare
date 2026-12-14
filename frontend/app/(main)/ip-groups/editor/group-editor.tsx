'use client';

import { useState } from 'react';
import { useRouter } from 'next/navigation';
import Link from 'next/link';
import { useTranslations, useFormatter } from 'next-intl';
import {
  PageHeader,
  SectionCard,
  KeyValueGrid,
  StatusBadge,
} from '@/components/common';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  type WAFIPGroup,
  type WAFIPGroupType,
  type WAFIPGroupSubscriptionFormat,
} from '@/lib/services/openflare';
import { parseAutomaticConfig } from '@/lib/utils/ip-group';
import { useSaveGroup } from '../components/group-actions';
import { MemberTable } from '../components/member-table';
import { ExprEditor } from './expr-editor';
import { ExprSyntaxCard } from './expr-syntax-card';
import { memberCoverage, splitMembers } from './members';

const kinds = ['manual', 'subscription', 'automatic'] as const;
const blankRule = { lookback: '1h', ttl: -1, rules: [] };

function ManualEntries({
  members,
  setMembers,
  draft,
  pending,
  setDraft,
}: {
  members: string[];
  setMembers: (ips: string[]) => void;
  draft: string;
  pending: ReturnType<typeof splitMembers>;
  setDraft: (value: string) => void;
}) {
  const t = useTranslations('ipGroups');
  const [bulk, setBulk] = useState(false);
  const { rows, invalid } = pending;
  function add() {
    if (invalid.length || !draft.trim()) return;
    setMembers(rows);
    setDraft('');
  }
  return (
    <SectionCard
      title={t('dialog.ipList')}
      description={t('dialog.ipListManualHint')}
      contentClassName='space-y-3'
    >
      <div className='flex flex-wrap items-start gap-2'>
        {bulk ? (
          <Textarea
            aria-label={t('intel.paste')}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            className='min-h-32 font-mono text-xs'
          />
        ) : (
          <Input
            aria-label={t('dialog.ipList')}
            placeholder='192.0.2.10, 198.51.100.0/24'
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            className='flex-1 min-w-44 font-mono'
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                add();
              }
            }}
            onPaste={(e) => {
              const text = e.clipboardData.getData('text');
              if (text.includes('\n')) {
                e.preventDefault();
                const { selectionStart, selectionEnd } = e.currentTarget;
                setDraft(
                  draft.slice(0, selectionStart ?? 0) +
                    text +
                    draft.slice(selectionEnd ?? draft.length),
                );
                setBulk(true);
              }
            }}
          />
        )}
        <Button
          type='button'
          size='sm'
          variant='secondary'
          onClick={add}
          disabled={!draft.trim() || !!invalid.length}
        >
          {t('intel.add')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => {
            setDraft(draft.replaceAll('\n', ', '));
            setBulk(!bulk);
          }}
        >
          {bulk ? t('intel.single') : t('intel.paste')}
        </Button>
      </div>
      <MemberTable
        ips={members}
        onRemove={(items) =>
          setMembers(members.filter((item) => !items.includes(item)))
        }
      />
    </SectionCard>
  );
}

type SubscriptionDraft = {
  format: WAFIPGroupSubscriptionFormat;
  url: string;
  mapping: string;
  seed: string;
};

function SubscriptionFields({
  feed,
  onChange,
}: {
  feed: SubscriptionDraft;
  onChange: (next: SubscriptionDraft) => void;
}) {
  const t = useTranslations('ipGroups');
  return (
    <SectionCard
      title={t('types.subscription')}
      contentClassName='space-y-3 text-sm'
    >
      <label className='block space-y-1.5'>
        {t('dialog.subscriptionUrl')}
        <Input
          type='url'
          required
          value={feed.url}
          onChange={(e) => onChange({ ...feed, url: e.target.value })}
          placeholder='https://example.com/ips'
        />
      </label>
      <div className='flex flex-wrap items-end gap-3'>
        <div className='space-y-1.5'>
          <label htmlFor='feed-format'>{t('dialog.subscriptionFormat')}</label>
          <Select
            value={feed.format}
            onValueChange={(value) =>
              onChange({
                ...feed,
                format: value as WAFIPGroupSubscriptionFormat,
              })
            }
          >
            <SelectTrigger id='feed-format'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value='text'>{t('dialog.formatText')}</SelectItem>
              <SelectItem value='json'>JSON</SelectItem>
            </SelectContent>
          </Select>
        </div>
        {feed.format === 'json' && (
          <label className='flex-1 min-w-40 space-y-1.5'>
            {t('dialog.mappingRule')}
            <Input
              value={feed.mapping}
              onChange={(e) => onChange({ ...feed, mapping: e.target.value })}
              placeholder={t('dialog.mappingPlaceholder')}
            />
          </label>
        )}
      </div>
      <details>
        <summary className='cursor-pointer text-xs text-muted-foreground'>
          {t('dialog.ipListSubscriptionHint')}
        </summary>
        <Textarea
          className='mt-2 font-mono text-xs'
          aria-label={t('dialog.ipList')}
          value={feed.seed}
          onChange={(e) => onChange({ ...feed, seed: e.target.value })}
        />
      </details>
    </SectionCard>
  );
}

export function GroupEditor({
  group,
  back,
}: {
  group?: WAFIPGroup;
  back: string;
}) {
  const t = useTranslations('ipGroups');
  const common = useTranslations('common');
  const waf = useTranslations('waf');
  const fmt = useFormatter();
  const router = useRouter();
  const save = useSaveGroup();
  const [kind, setKind] = useState<WAFIPGroupType>(group?.type ?? 'manual');
  const [name, setName] = useState(group?.name ?? '');
  const [enabled, setEnabled] = useState(group?.enabled ?? true);
  const [members, setMembers] = useState(group?.ip_list ?? []);
  const [draft, setDraft] = useState('');
  const [feed, setFeed] = useState<SubscriptionDraft>(() => ({
    url: group?.subscription_url ?? '',
    format: group?.subscription_format ?? 'text',
    mapping: group?.subscription_mapping_rule ?? '',
    seed: group?.ip_list.join('\n') ?? '',
  }));
  const [interval, setIntervalMinutes] = useState(
    String(group?.sync_interval_minutes || 1440),
  );
  const [raw, setRaw] = useState(() =>
    JSON.stringify(
      group?.type === 'automatic' ? group.auto_config : blankRule,
      null,
      2,
    ),
  );
  const [error, setError] = useState('');
  const subscription = kind === 'subscription';
  const pending =
    kind === 'manual'
      ? splitMembers(draft, members)
      : splitMembers(subscription ? feed.seed : '');
  const list = kind === 'automatic' ? (group?.ip_list ?? []) : pending.rows;
  const invalid = pending.invalid;
  const canSave = !save.isPending && !!name.trim() && !invalid.length;
  const coverage = kind === 'manual' ? memberCoverage(list) : null;

  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canSave) return;
    let auto = {};
    if (kind === 'automatic') {
      try {
        auto = parseAutomaticConfig(raw, waf('autoConfigMustBeObject'));
      } catch {
        setError(waf('autoConfigInvalid'));
        return;
      }
    }
    save.mutate(
      {
        id: group?.id,
        payload: {
          name: name.trim(),
          type: kind,
          enabled,
          ip_list: list,
          auto_config: auto,
          subscription_url: subscription ? feed.url.trim() : '',
          subscription_mapping_rule:
            subscription && feed.format === 'json' ? feed.mapping.trim() : '',
          subscription_format: subscription ? feed.format : 'text',
          sync_interval_minutes: kind === 'manual' ? 1440 : Number(interval),
        },
      },
      {
        onSuccess: (result) =>
          router.replace('/ip-groups/detail?id=' + result.id),
      },
    );
  }

  return (
    <form onSubmit={submit} className='space-y-5'>
      <PageHeader
        title={
          group ? t('dialog.editTitle', { name: group.name }) : t('create')
        }
        actions={
          <>
            <Button asChild variant='outline' size='sm'>
              <Link href={back}>{common('cancel')}</Link>
            </Button>
            <Button type='submit' size='sm' disabled={!canSave}>
              {save.isPending
                ? t('dialog.saving')
                : group
                  ? t('dialog.save')
                  : t('create')}
            </Button>
          </>
        }
      />
      <div className='grid items-start gap-5 lg:grid-cols-[minmax(0,2fr)_minmax(18rem,1fr)]'>
        <div className='min-w-0 space-y-4'>
          <SectionCard
            title={t('intel.basic')}
            description={t('intel.nameHint')}
            contentClassName='flex flex-wrap items-end gap-5'
          >
            <label className='min-w-44 flex-1 space-y-1.5 text-sm'>
              {t('dialog.name')}
              <Input
                required
                maxLength={255}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label className='flex items-center gap-2 text-sm h-9'>
              <Switch
                aria-label={t('dialog.enable')}
                checked={enabled}
                onCheckedChange={setEnabled}
              />
              {t('dialog.enable')}
            </label>
          </SectionCard>
          <SectionCard
            title={t('dialog.type')}
            contentClassName='grid gap-3 md:grid-cols-3'
          >
            {kinds.map((value) => (
              <label
                key={value}
                className={
                  'flex items-start gap-2 rounded-lg border border-dashed p-3 cursor-pointer ' +
                  (kind === value ? 'border-primary bg-primary/5' : '')
                }
              >
                <input
                  className='mt-1 accent-primary'
                  type='radio'
                  name='kind'
                  checked={kind === value}
                  aria-label={t(`types.${value}`)}
                  onChange={() => {
                    setKind(value);
                    setError('');
                  }}
                />
                <span className='space-y-1'>
                  <span className='block text-sm font-medium'>
                    {t(`types.${value}`)}
                  </span>
                  <span className='block text-xs text-muted-foreground'>
                    {t(`intel.${value}`)}
                  </span>
                </span>
              </label>
            ))}
          </SectionCard>
          {kind === 'manual' ? (
            <ManualEntries
              members={members}
              setMembers={setMembers}
              draft={draft}
              pending={pending}
              setDraft={setDraft}
            />
          ) : (
            <>
              {kind === 'subscription' ? (
                <SubscriptionFields feed={feed} onChange={setFeed} />
              ) : (
                <ExprEditor
                  value={raw}
                  onChange={(value) => {
                    setRaw(value);
                    setError('');
                  }}
                />
              )}
              {error && (
                <p role='alert' className='text-sm text-destructive'>
                  {error}
                </p>
              )}
              <label className='block space-y-1.5 text-sm'>
                {t('dialog.syncInterval')}
                <Input
                  className='max-w-48'
                  type='number'
                  required
                  min={1}
                  max={43200}
                  step={1}
                  value={interval}
                  onChange={(e) => setIntervalMinutes(e.target.value)}
                />
              </label>
            </>
          )}
          {!!invalid.length && (
            <p className='text-xs text-destructive break-all' role='alert'>
              {t('intel.invalid', { count: invalid.length, value: invalid[0] })}
            </p>
          )}
        </div>
        <aside className='min-w-0 space-y-4'>
          <SectionCard
            title={t('intel.summary')}
            action={
              <StatusBadge tone={enabled ? 'success' : 'neutral'}>
                {enabled ? t('enabled') : t('disabled')}
              </StatusBadge>
            }
          >
            <KeyValueGrid
              dashed={false}
              columns={1}
              className='gap-0 [&>div]:px-0'
              items={[
                { label: t('dialog.type'), value: t(`types.${kind}`) },
                { label: t('columns.ipCount'), value: fmt.number(list.length) },
                ...(coverage
                  ? [
                      {
                        label: t('intel.coverage'),
                        value: t('intel.ipCounts', {
                          v4: fmt.number(coverage.ipv4),
                          v6: fmt.number(coverage.ipv6),
                        }),
                      },
                    ]
                  : []),
                {
                  label: t('columns.refCount'),
                  value: group?.referenced_by_rule_count ?? 0,
                },
              ]}
            />
          </SectionCard>
          {kind === 'automatic' ? (
            <ExprSyntaxCard />
          ) : (
            <SectionCard title={t('intel.referenceTitle')}>
              <p className='text-xs leading-relaxed text-muted-foreground'>
                {t('intel.subtitle')}
              </p>
            </SectionCard>
          )}
        </aside>
      </div>
    </form>
  );
}
