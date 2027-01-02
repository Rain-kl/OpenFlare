'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  GitBranch,
  Save,
} from 'lucide-react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { useTranslations } from 'next-intl';
import { useEffect, useState, type MouseEvent } from 'react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  ErrorInline,
  LoadingStateWithBorder,
} from '@/components/common';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible';
import { Field, FieldLabel } from '@/components/ui/field';
import { Spinner } from '@/components/ui/spinner';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Textarea } from '@/components/ui/textarea';
import {
  CloudflareService,
  cloudflareQueryKey,
  SmartDNSService,
  smartdnsQueryKey,
  type CloudflareGroup,
  type SmartDNSPolicy,
  type SmartDNSPolicyValidateInput,
} from '@/lib/services/openflare';
import { safePrettyJson } from '@/lib/utils';
import { getErrorMessage } from '../../../../websites/components/website-utils';
import { flowNodeType, isValidAnswerSetting } from '../../flow-graph';
import { PolicyFlowEditor } from '../../policy-flow-editor';
import { PresetRuleFields } from '../../preset-rule-fields';
import { PolicyBasics } from './policy-basics';
import {
  balanceWeights,
  buildPolicyPayload,
  createPolicyCopyDraft,
  createPolicyDraft,
  type PolicyDraft,
  type PolicyEditorMode,
  routingKey,
  smartWeights,
} from './policy-draft';

const policiesHref = '/dns/smartdns#policies';

export function SmartDNSPolicyEditor() {
  const t = useTranslations('smartdns.policies');
  const params = useSearchParams();
  const rawID = params.get('id');
  const rawCopyFrom = params.get('copyFrom');
  const isEdit = rawID !== null;
  const isCopy = !isEdit && rawCopyFrom !== null;
  const targetID = isEdit ? Number(rawID) : isCopy ? Number(rawCopyFrom) : NaN;
  const validID = Number.isSafeInteger(targetID) && targetID > 0;
  const policyQuery = useQuery({
    queryKey: [...smartdnsQueryKey, 'policy', targetID],
    queryFn: () => SmartDNSService.getPolicy(targetID),
    enabled: (isEdit || isCopy) && validID,
  });
  if (!isEdit && !isCopy) return <PolicyForm key='new' />;
  if (!validID || policyQuery.isError) {
    return (
      <div className='flex w-full flex-col items-start gap-4 py-6 px-1'>
        <Button variant='outline' asChild>
          <Link href={policiesHref}>
            <ArrowLeft data-icon='inline-start' />
            {t('backToPolicies')}
          </Link>
        </Button>
        <ErrorInline
          message={
            validID ? getErrorMessage(policyQuery.error) : t('invalidPolicyId')
          }
          onRetry={validID ? () => void policyQuery.refetch() : undefined}
        />
      </div>
    );
  }
  if (!policyQuery.data)
    return (
      <LoadingStateWithBorder icon={GitBranch} description={t('loading')} />
    );
  return isCopy ? (
    <PolicyForm key={`copy-${targetID}`} copyFrom={policyQuery.data} />
  ) : (
    <PolicyForm key={targetID} policy={policyQuery.data} />
  );
}

function PolicyForm({
  policy,
  copyFrom,
}: {
  policy?: SmartDNSPolicy;
  copyFrom?: SmartDNSPolicy;
}) {
  const t = useTranslations('smartdns.policies');
  const flow = useTranslations('smartdns.flow');
  const common = useTranslations('common');
  const router = useRouter();
  const queryClient = useQueryClient();
  const [initial] = useState(() =>
    copyFrom
      ? createPolicyCopyDraft(copyFrom, t('copyNameSuffix'))
      : createPolicyDraft(policy),
  );
  const [draft, setDraft] = useState(initial);
  const [section, setSection] = useState(
    policy && initial.mode === 'flow' ? 'routing' : 'basics',
  );
  const [exitOpen, setExitOpen] = useState(false);
  const [formError, setFormError] = useState('');
  const dirty =
    draft !== initial && JSON.stringify(draft) !== JSON.stringify(initial);
  const edit = (patch: Partial<PolicyDraft>) =>
    setDraft((previous) => ({ ...previous, ...patch }));

  useEffect(() => {
    if (!dirty) return;
    const preventUnload = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', preventUnload);
    return () => window.removeEventListener('beforeunload', preventUnload);
  }, [dirty]);

  const payload = buildPolicyPayload(
    draft,
    policy,
    copyFrom?.config?.filters?.node_ids,
  );
  const [initialRouting] = useState(() =>
    routingKey(buildPolicyPayload(initial, policy)),
  );
  const checkImpact =
    !!policy &&
    dirty &&
    (draft.enabled || initial.enabled) &&
    routingKey(payload) !== initialRouting;
  const impact = useQuery({
    queryKey: [...cloudflareQueryKey, 'groups'],
    enabled: checkImpact,
    queryFn: () => CloudflareService.listGroups(),
    select: (groups) =>
      groups.filter(
        (g) =>
          g.enabled &&
          g.target_mode === 'smartdns' &&
          g.smartdns_policy_id === policy?.id,
      ),
  });
  const validationKey = JSON.stringify([
    payload.strategy_type,
    payload.config,
    payload.jdm_json,
  ]);
  const validateMutation = useMutation({
    mutationFn: ({
      input,
    }: {
      key: string;
      input: SmartDNSPolicyValidateInput;
    }) => SmartDNSService.validatePolicy(input),
  });
  const saveMutation = useMutation({
    mutationFn: () =>
      policy
        ? SmartDNSService.updatePolicy(policy.id, payload)
        : SmartDNSService.createPolicy(payload),
    onSuccess: (saved) => {
      queryClient.setQueryData(
        [...smartdnsQueryKey, 'policy', saved.id],
        saved,
      );
      void queryClient.invalidateQueries({ queryKey: smartdnsQueryKey });
      toast.success(t(policy ? 'updated' : 'created'));
      router.replace(policiesHref);
    },
    onError: (error) => setFormError(getErrorMessage(error)),
  });
  const busy = validateMutation.isPending || saveMutation.isPending;
  const relevantValidation = validateMutation.variables?.key === validationKey;
  const validationError =
    relevantValidation && validateMutation.error
      ? getErrorMessage(validateMutation.error)
      : undefined;
  const compiledJdm = relevantValidation
    ? validateMutation.data?.compiled_jdm
    : undefined;
  const checkBranchAnswers = () => {
    if (draft.mode !== 'flow') return true;
    const emptyAlias = draft.graph.nodes.find(
      (node) => node.data.target_cname?.trim() === '',
    );
    if (emptyAlias) {
      setSection('routing');
      setFormError(
        flow('missingTarget', { node: emptyAlias.label || emptyAlias.id }),
      );
      return false;
    }
    const invalidNode = draft.graph.nodes.find((node) => {
      if (flowNodeType(node) !== 'action' || node.data.no_data) return false;
      return [node.data, node.data.backup].some(
        (answers) =>
          answers &&
          ((answers.max_answers !== undefined &&
            !isValidAnswerSetting('max_answers', answers.max_answers)) ||
            (answers.ttl !== undefined &&
              !isValidAnswerSetting('ttl', answers.ttl))),
      );
    });
    if (!invalidNode) return true;
    setSection('routing');
    setFormError(
      flow('invalidBranchAnswers', {
        node: invalidNode.label.trim() || invalidNode.id,
      }),
    );
    return false;
  };
  const validate = () => {
    setFormError('');
    if (!checkBranchAnswers()) return;
    validateMutation.mutate({
      key: validationKey,
      input: {
        policy_id: policy?.id,
        strategy_type: payload.strategy_type,
        config: payload.config,
        jdm_json: payload.jdm_json,
      },
    });
  };
  const validateAndSave = () => {
    if (busy) return;
    setFormError('');
    if (
      !payload.name ||
      (draft.scope === 'domains' && !payload.scope_domains.length) ||
      !draft.priority.trim() ||
      !Number.isInteger(payload.priority) ||
      !isValidAnswerSetting('ttl', payload.ttl) ||
      !isValidAnswerSetting('max_answers', payload.max_answers)
    ) {
      setSection('basics');
      setFormError(
        t(
          !payload.name
            ? 'missingPolicyName'
            : draft.scope === 'domains' && !payload.scope_domains.length
              ? 'missingScopeDomains'
              : 'invalidAnswerSettings',
        ),
      );
      return;
    }
    if (draft.mode === 'jdm' && !draft.jdm.trim()) {
      setSection('routing');
      setFormError(t('missingJdmJson'));
      return;
    }
    if (checkBranchAnswers()) saveMutation.mutate();
  };
  const switchMode = (mode: PolicyEditorMode) => {
    if (mode === draft.mode) return;
    if (mode === 'flow' || mode === 'jdm') {
      edit({ mode, jdm: draft.jdm || compiledJdm || '' });
      setSection('routing');
    } else {
      edit({
        mode,
        preset: {
          ...draft.preset,
          ...(mode === 'load_balance' ? balanceWeights : smartWeights),
        },
      });
    }
  };
  const goBack = (event: MouseEvent<HTMLAnchorElement>) => {
    if (
      !dirty ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    event.preventDefault();
    setExitOpen(true);
  };

  return (
    <div className='flex w-full min-w-0 flex-col gap-4 py-6 px-1'>
      <Button variant='ghost' size='sm' className='self-start' asChild>
        <Link href={policiesHref} onClick={goBack}>
          <ArrowLeft data-icon='inline-start' />
          {t('backToPolicies')}
        </Link>
      </Button>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex min-w-0 items-center gap-2'>
          <GitBranch className='size-5 shrink-0 text-primary' />
          <h1 className='text-2xl font-semibold tracking-tight wrap-anywhere'>
            {policy
              ? t('editNamedPolicy', { name: policy.name })
              : copyFrom
                ? t('copyNamedPolicy', { name: copyFrom.name })
                : t('createTitle')}
          </h1>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          {section === 'routing' &&
            (draft.mode === 'flow' || draft.mode === 'jdm') && (
              <Button
                variant='outline'
                size='sm'
                disabled={busy || (draft.mode === 'jdm' && !draft.jdm.trim())}
                onClick={validate}
              >
                {validateMutation.isPending ? (
                  <Spinner />
                ) : (
                  <CheckCircle2 data-icon='inline-start' />
                )}
                {draft.mode === 'flow' ? t('validateFlow') : t('validateJson')}
              </Button>
            )}
          <Button
            size='sm'
            data-testid='sdns-pol-save'
            disabled={
              busy || (checkImpact && (impact.isFetching || impact.isError))
            }
            onClick={validateAndSave}
          >
            {saveMutation.isPending ? (
              <Spinner />
            ) : (
              <Save data-icon='inline-start' />
            )}
            {t('save')}
          </Button>
        </div>
      </div>
      {checkImpact && impact.isError && (
        <ErrorInline
          message={getErrorMessage(impact.error)}
          onRetry={() => void impact.refetch()}
        />
      )}
      {checkImpact && !!impact.data?.length && (
        <Collapsible className='rounded-lg border border-dashed px-3 py-1 text-sm'>
          <div className='flex flex-wrap items-center gap-x-3'>
            <span>
              {t('publishImpact', {
                groups: impact.data.length,
                domains: impact.data.reduce(
                  (count, group) => count + group.member_count,
                  0,
                ),
              })}
            </span>
            <CollapsibleTrigger asChild>
              <Button
                type='button'
                variant='link'
                size='sm'
                className='group px-0'
                data-testid='policy-impact-toggle'
              >
                <span className='group-data-[state=open]:hidden'>
                  {t('showImpact')}
                </span>
                <span className='hidden group-data-[state=open]:inline'>
                  {t('hideImpact')}
                </span>
              </Button>
            </CollapsibleTrigger>
          </div>
          <CollapsibleContent className='max-h-64 divide-y divide-dashed overflow-y-auto'>
            {impact.data.map((group) => (
              <ImpactGroup key={group.id} group={group} />
            ))}
          </CollapsibleContent>
        </Collapsible>
      )}
      {formError && (
        <Alert variant='destructive'>
          <AlertDescription>{formError}</AlertDescription>
        </Alert>
      )}
      <Tabs
        value={section}
        onValueChange={setSection}
        inert={saveMutation.isPending}
      >
        <div className='border-b border-dashed pb-1'>
          <TabsList variant='line'>
            <TabsTrigger value='basics'>{t('tabBasics')}</TabsTrigger>
            <TabsTrigger value='routing'>
              {draft.mode === 'flow' ? t('tabFlow') : t('tabRouting')}
            </TabsTrigger>
          </TabsList>
        </div>
        <TabsContent value='basics' className='pt-2'>
          <div className='flex flex-col gap-4'>
            <PolicyBasics
              draft={draft}
              onChange={edit}
              onModeChange={switchMode}
            />
            <Button
              className='self-start'
              variant='outline'
              onClick={() => setSection('routing')}
            >
              {t('tabRouting')}
              <ArrowRight data-icon='inline-end' />
            </Button>
          </div>
        </TabsContent>
        <TabsContent value='routing' className='min-w-0 pt-2'>
          <div className='flex min-w-0 flex-col gap-3'>
            {(validationError || compiledJdm) && (
              <Alert variant={validationError ? 'destructive' : 'default'}>
                {!validationError && <CheckCircle2 />}
                <AlertDescription>
                  {validationError || t('validatedToast')}
                </AlertDescription>
              </Alert>
            )}
            {draft.mode === 'flow' ? (
              <>
                <PolicyFlowEditor
                  policyTTL={payload.ttl}
                  graph={draft.graph}
                  onChange={(update) => {
                    setFormError('');
                    setDraft((previous) => ({
                      ...previous,
                      graph: update(previous.graph),
                    }));
                  }}
                />
                {compiledJdm && (
                  <details className='rounded-lg border border-dashed p-4'>
                    <summary className='cursor-pointer text-sm font-medium'>
                      {t('compiledPreview')}
                    </summary>
                    <pre className='mt-3 max-h-72 overflow-auto font-mono text-xs'>
                      {safePrettyJson(compiledJdm)}
                    </pre>
                    <Button
                      variant='outline'
                      size='sm'
                      className='mt-3'
                      onClick={() =>
                        edit({
                          mode: 'jdm',
                          jdm: safePrettyJson(compiledJdm),
                        })
                      }
                    >
                      {t('editCompiledJson')}
                    </Button>
                  </details>
                )}
              </>
            ) : draft.mode === 'jdm' ? (
              <Field>
                <FieldLabel htmlFor='sdns-policy-jdm'>
                  {t('jdmJsonLabel')}
                </FieldLabel>
                <Textarea
                  id='sdns-policy-jdm'
                  rows={24}
                  className='font-mono text-sm'
                  value={draft.jdm}
                  spellCheck={false}
                  onChange={(event) => edit({ jdm: event.target.value })}
                />
              </Field>
            ) : (
              <div className='rounded-lg border border-dashed p-4'>
                <PresetRuleFields
                  rules={draft.preset}
                  onChange={(patch) =>
                    setDraft((previous) => ({
                      ...previous,
                      preset: { ...previous.preset, ...patch },
                    }))
                  }
                />
              </div>
            )}
          </div>
        </TabsContent>
      </Tabs>
      <ConfirmDialog
        open={exitOpen}
        onOpenChange={setExitOpen}
        title={t('leaveTitle')}
        description={t('leaveDescription')}
        confirmLabel={t('leaveConfirm')}
        cancelLabel={common('cancel')}
        tone='default'
        onConfirm={() => router.push(policiesHref)}
      />
    </div>
  );
}

function ImpactGroup({ group }: { group: CloudflareGroup }) {
  const detail = useQuery({
    queryKey: [...cloudflareQueryKey, 'groups', group.id],
    queryFn: () => CloudflareService.getGroup(group.id),
  });
  return (
    <div className='space-y-1 py-2 wrap-anywhere'>
      <p>
        <strong>{group.name}</strong> · {group.smartdns_target_host}
      </p>
      {detail.isPending && <Spinner />}
      {detail.isError && (
        <ErrorInline
          message={getErrorMessage(detail.error)}
          onRetry={() => void detail.refetch()}
        />
      )}
      {detail.data && (
        <p className='text-muted-foreground'>
          {detail.data.members.map((m) => m.domain).join(', ')}
        </p>
      )}
    </div>
  );
}
