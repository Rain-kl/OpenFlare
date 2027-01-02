'use client';

import { useEffect, useState } from 'react';
import { zodResolver } from '@hookform/resolvers/zod';
import { ChevronDown, ShieldCheck, TriangleAlert } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useForm } from 'react-hook-form';
import { z } from 'zod';

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible';
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import type { CacheShareScope, ProxyRouteItem } from '@/lib/services/openflare';
import { cn } from '@/lib/utils';

import {
  linesFromTextarea,
  normalizeCacheShareScope,
  validateCachePathList,
  validateCachePathRule,
  validateCacheRules,
} from '../../components/helpers';
import { proxyRouteFormIds } from '../helpers';
import { useRouteSectionSave } from '../hooks/use-route-section-save';
import {
  CacheExpertFields,
  CacheQueryKeyField,
  type CacheAdvancedFormState,
  getCacheAdvancedErrorTier,
  validateCacheAdvancedState,
} from './cache-advanced-fields';
import { CacheHelpButton, PathListField } from './cache-path-list-field';
import { CachePurgeCard } from './cache-purge-card';
import { SectionShell } from './section-shell';

function initialAdvancedState(route: ProxyRouteItem): CacheAdvancedFormState {
  const ck = route.cache_advanced?.cache_key;
  const su = route.cache_advanced?.signed_url;
  return {
    query_mode: ck?.query_mode ?? 'include_all',
    query_params: ck?.query_params ?? [],
    extra_vary_headers: ck?.extra_vary_headers ?? [],
    signed_url_enabled: su?.enabled ?? false,
    signed_url_secret: '',
    signed_url_has_secret: su?.has_secret ?? false,
    signed_url_paths: su?.paths ?? [],
    signed_url_sign_param: su?.sign_param || 'sign',
    signed_url_expires_param: su?.expires_param || 'expires',
    signed_url_bind_client_ip: su?.bind_client_ip ?? false,
    signed_url_clock_skew_sec: su?.clock_skew_sec ?? 0,
  };
}

type CachePolicy = 'static' | 'all' | 'suffix' | 'path_prefix' | 'path_exact';
type CachePreset = 'safe_static' | 'public_dirs' | 'custom';

type CacheValues = {
  cache_enabled: boolean;
  cache_policy: CachePolicy;
  cache_share_scope: CacheShareScope;
  cache_public_paths: string[];
  cache_exclude_paths: string[];
  cache_rules_text: string;
  cache_advanced: CacheAdvancedFormState;
};

interface CacheSectionProps {
  route: ProxyRouteItem;
  onRouteUpdate: (route: ProxyRouteItem) => void;
  onSavingChange?: (saving: boolean) => void;
}

/** Map API/DB values for the form. Legacy empty/url → all (compat). */
function normalizeCachePolicyValue(
  policy: string | undefined | null,
  enabled = true,
): CachePolicy {
  if (!enabled) {
    return 'static';
  }
  const value = (policy || '').trim();
  if (!value || value === 'url' || value === 'all') return 'all';
  if (value === 'static') return 'static';
  if (value === 'suffix' || value === 'path_prefix' || value === 'path_exact') {
    return value;
  }
  return 'static';
}

function needsRulesForPolicy(policy: string) {
  return (
    policy === 'suffix' || policy === 'path_prefix' || policy === 'path_exact'
  );
}

function derivePreset(
  policy: CachePolicy,
  scope: CacheShareScope,
): CachePreset {
  if (policy === 'static' && scope === 'origin_explicit') return 'safe_static';
  if (policy === 'static' && scope === 'public_paths') return 'public_dirs';
  return 'custom';
}

function shouldOpenRulesTier(route: ProxyRouteItem) {
  return (
    (route.cache_exclude_path_list?.length ?? 0) > 0 ||
    (route.cache_advanced?.cache_key?.query_mode ?? 'include_all') !==
      'include_all'
  );
}

function shouldOpenExpertTier(route: ProxyRouteItem) {
  const scope = normalizeCacheShareScope(
    route.cache_share_scope,
    route.cache_enabled,
  );
  return (
    scope === 'edge_protected' ||
    Boolean(route.cache_advanced?.signed_url?.enabled) ||
    (route.cache_advanced?.cache_key?.extra_vary_headers?.length ?? 0) > 0
  );
}

const PRESET_OPTIONS: Array<{
  value: CachePreset;
  titleKey: 'cachePresetStatic' | 'cachePresetPublicDirs' | 'cachePresetCustom';
  descKey:
    | 'cachePresetStaticDesc'
    | 'cachePresetPublicDirsDesc'
    | 'cachePresetCustomDesc';
  recommended?: boolean;
}> = [
  {
    value: 'safe_static',
    titleKey: 'cachePresetStatic',
    descKey: 'cachePresetStaticDesc',
    recommended: true,
  },
  {
    value: 'public_dirs',
    titleKey: 'cachePresetPublicDirs',
    descKey: 'cachePresetPublicDirsDesc',
  },
  {
    value: 'custom',
    titleKey: 'cachePresetCustom',
    descKey: 'cachePresetCustomDesc',
  },
];

const SHARE_SCOPE_OPTIONS: Array<{
  value: CacheShareScope;
  titleKey:
    | 'cacheShareScopeOrigin'
    | 'cacheShareScopePublic'
    | 'cacheShareScopeProtected';
  descKey:
    | 'cacheShareScopeOriginDesc'
    | 'cacheShareScopePublicDesc'
    | 'cacheShareScopeProtectedDesc';
}> = [
  {
    value: 'origin_explicit',
    titleKey: 'cacheShareScopeOrigin',
    descKey: 'cacheShareScopeOriginDesc',
  },
  {
    value: 'public_paths',
    titleKey: 'cacheShareScopePublic',
    descKey: 'cacheShareScopePublicDesc',
  },
  {
    value: 'edge_protected',
    titleKey: 'cacheShareScopeProtected',
    descKey: 'cacheShareScopeProtectedDesc',
  },
];

export function CacheSection({
  route,
  onRouteUpdate,
  onSavingChange,
}: CacheSectionProps) {
  const t = useTranslations('proxyRoutes');
  const initialPolicy = normalizeCachePolicyValue(
    route.cache_policy,
    route.cache_enabled,
  );
  const [draftErrors, setDraftErrors] = useState<Record<string, boolean>>({});
  const hasDraftError = Object.values(draftErrors).some(Boolean);
  const setDraftErrorFlag = (source: string, hasError: boolean) => {
    setDraftErrors((prev) =>
      prev[source] === hasError ? prev : { ...prev, [source]: hasError },
    );
  };
  const [rulesOpen, setRulesOpen] = useState(() => shouldOpenRulesTier(route));
  const [expertOpen, setExpertOpen] = useState(() =>
    shouldOpenExpertTier(route),
  );
  const [customSelected, setCustomSelected] = useState(false);

  const cacheSchema = z
    .object({
      cache_enabled: z.boolean(),
      cache_policy: z.enum([
        'static',
        'all',
        'suffix',
        'path_prefix',
        'path_exact',
      ]),
      cache_share_scope: z.enum([
        'origin_explicit',
        'public_paths',
        'edge_protected',
      ]),
      cache_public_paths: z.array(z.string()),
      cache_exclude_paths: z.array(z.string()),
      cache_rules_text: z.string(),
      cache_advanced: z.custom<CacheAdvancedFormState>(),
    })
    .superRefine((value, context) => {
      if (!value.cache_enabled) {
        return;
      }

      const rules = linesFromTextarea(value.cache_rules_text);
      const error = validateCacheRules(value.cache_policy, rules, t);
      if (error) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['cache_rules_text'],
          message: error,
        });
      }

      if (value.cache_share_scope === 'public_paths') {
        const publicError = validateCachePathList(
          value.cache_public_paths,
          true,
          t,
        );
        if (publicError) {
          context.addIssue({
            code: z.ZodIssueCode.custom,
            path: ['cache_public_paths'],
            message: publicError,
          });
        }
      }

      const excludeError = validateCachePathList(
        value.cache_exclude_paths,
        false,
        t,
      );
      if (excludeError) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['cache_exclude_paths'],
          message: excludeError,
        });
      }

      const advancedError = validateCacheAdvancedState(
        value.cache_enabled,
        value.cache_advanced,
        t,
      );
      if (advancedError) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['cache_advanced'],
          message: advancedError,
        });
      }
    });

  const { saving, save } = useRouteSectionSave(
    route,
    onRouteUpdate,
    onSavingChange,
  );

  const form = useForm<CacheValues>({
    resolver: zodResolver(cacheSchema),
    defaultValues: {
      cache_enabled: route.cache_enabled,
      cache_policy: initialPolicy,
      cache_share_scope: normalizeCacheShareScope(
        route.cache_share_scope,
        route.cache_enabled,
      ),
      cache_public_paths: route.cache_public_path_list ?? [],
      cache_exclude_paths: route.cache_exclude_path_list ?? [],
      cache_rules_text: route.cache_rule_list.join('\n'),
      cache_advanced: initialAdvancedState(route),
    },
  });

  useEffect(() => {
    const nextPolicy = normalizeCachePolicyValue(
      route.cache_policy,
      route.cache_enabled,
    );
    form.reset({
      cache_enabled: route.cache_enabled,
      cache_policy: nextPolicy,
      cache_share_scope: normalizeCacheShareScope(
        route.cache_share_scope,
        route.cache_enabled,
      ),
      cache_public_paths: route.cache_public_path_list ?? [],
      cache_exclude_paths: route.cache_exclude_path_list ?? [],
      cache_rules_text: route.cache_rule_list.join('\n'),
      cache_advanced: initialAdvancedState(route),
    });
    if (shouldOpenRulesTier(route)) {
      setRulesOpen(true);
    }
    if (shouldOpenExpertTier(route)) {
      setExpertOpen(true);
    }
    setCustomSelected(false);
    setDraftErrors({});
  }, [form, route]);

  const advancedState = form.watch('cache_advanced');
  const watchedEnabled = form.watch('cache_enabled');
  const watchedPolicy = form.watch('cache_policy');
  const watchedScope = form.watch('cache_share_scope');
  const watchedPublicPaths = form.watch('cache_public_paths');
  const watchedExcludePaths = form.watch('cache_exclude_paths');
  const needsRules = needsRulesForPolicy(watchedPolicy);

  const derivedPreset = derivePreset(watchedPolicy, watchedScope);
  const activePreset: CachePreset = customSelected ? 'custom' : derivedPreset;

  const rulesTierCount =
    Number(watchedExcludePaths.length > 0) +
    Number(advancedState.query_mode !== 'include_all');
  const expertTierCount =
    Number(watchedScope === 'edge_protected') +
    Number(advancedState.extra_vary_headers.length > 0) +
    Number(advancedState.signed_url_enabled);

  const policyLabelMap: Record<CachePolicy, string> = {
    static: t('cachePresetStatic'),
    all: t('policyAll'),
    suffix: t('policySuffix'),
    path_prefix: t('policyPrefix'),
    path_exact: t('policyExact'),
  };
  const scopeSummary =
    watchedScope === 'public_paths'
      ? t('cacheSummaryPublicCount', { count: watchedPublicPaths.length })
      : watchedScope === 'edge_protected'
        ? t('cacheShareScopeProtected')
        : t('cacheShareScopeOrigin');
  const summaryParts = [policyLabelMap[watchedPolicy], scopeSummary];
  if (watchedExcludePaths.length > 0) {
    summaryParts.push(
      t('cacheSummaryExcludeCount', { count: watchedExcludePaths.length }),
    );
  }
  if (advancedState.query_mode !== 'include_all') {
    summaryParts.push(t('cacheSummaryQueryCustom'));
  }
  if (advancedState.signed_url_enabled) {
    summaryParts.push(t('cacheSummarySignedUrl'));
  }

  const rulesHint =
    watchedPolicy === 'suffix'
      ? t('cacheHintSuffix')
      : watchedPolicy === 'path_prefix'
        ? t('cacheHintPrefix')
        : watchedPolicy === 'path_exact'
          ? t('cacheHintExact')
          : watchedPolicy === 'static'
            ? t('cacheHintStatic')
            : t('cacheHintNone');

  const rulesPlaceholder =
    watchedPolicy === 'suffix'
      ? 'jpg\ncss\njs'
      : watchedPolicy === 'path_prefix'
        ? '/assets\n/static'
        : watchedPolicy === 'path_exact'
          ? '/robots.txt\n/manifest.json'
          : t('cachePlaceholderNone');

  const advancedError = form.formState.errors.cache_advanced?.message;

  const handlePresetSelect = (preset: CachePreset) => {
    if (!watchedEnabled) {
      return;
    }
    if (preset === 'safe_static') {
      setCustomSelected(false);
      form.setValue('cache_policy', 'static', {
        shouldDirty: true,
        shouldValidate: true,
      });
      form.setValue('cache_share_scope', 'origin_explicit', {
        shouldDirty: true,
        shouldValidate: true,
      });
      return;
    }
    if (preset === 'public_dirs') {
      setCustomSelected(false);
      form.setValue('cache_policy', 'static', {
        shouldDirty: true,
        shouldValidate: true,
      });
      form.setValue('cache_share_scope', 'public_paths', {
        shouldDirty: true,
        shouldValidate: true,
      });
      return;
    }
    setCustomSelected(true);
  };

  return (
    <div className='space-y-4'>
      <SectionShell
        title={t('cache')}
        description={t('cacheDesc')}
        titleExtra={<CacheHelpButton />}
        formId={proxyRouteFormIds.cache}
        saving={saving}
      >
        <Form {...form}>
          <form
            id={proxyRouteFormIds.cache}
            className='space-y-4'
            onSubmit={form.handleSubmit(
              async (values) => {
                if (hasDraftError) {
                  return;
                }
                const rules = linesFromTextarea(values.cache_rules_text);
                await save(
                  {
                    cache_enabled: values.cache_enabled,
                    cache_policy: values.cache_enabled
                      ? values.cache_policy
                      : '',
                    cache_rules:
                      values.cache_enabled &&
                      needsRulesForPolicy(values.cache_policy)
                        ? rules
                        : [],
                    cache_share_scope: values.cache_enabled
                      ? values.cache_share_scope
                      : 'origin_explicit',
                    cache_public_paths:
                      values.cache_enabled &&
                      values.cache_share_scope === 'public_paths'
                        ? values.cache_public_paths
                        : [],
                    cache_exclude_paths: values.cache_enabled
                      ? values.cache_exclude_paths
                      : [],
                    cache_advanced: {
                      cache_key: values.cache_enabled
                        ? {
                            query_mode: advancedState.query_mode,
                            query_params: advancedState.query_params,
                            extra_vary_headers:
                              advancedState.extra_vary_headers,
                          }
                        : undefined,
                      signed_url: {
                        enabled: advancedState.signed_url_enabled,
                        secret: advancedState.signed_url_secret || undefined,
                        paths: advancedState.signed_url_paths,
                        sign_param: advancedState.signed_url_sign_param,
                        expires_param: advancedState.signed_url_expires_param,
                        bind_client_ip: advancedState.signed_url_bind_client_ip,
                        clock_skew_sec: advancedState.signed_url_clock_skew_sec,
                      },
                    },
                  },
                  t('cacheSaved'),
                );
              },
              (errors) => {
                if (errors.cache_rules_text) {
                  setCustomSelected(true);
                }
                if (errors.cache_exclude_paths) {
                  setRulesOpen(true);
                }
                if (errors.cache_advanced) {
                  const current = form.getValues();
                  const tier = getCacheAdvancedErrorTier(
                    current.cache_enabled,
                    current.cache_advanced,
                  );
                  if (tier === 'rules') {
                    setRulesOpen(true);
                  } else if (tier === 'expert') {
                    setExpertOpen(true);
                  }
                }
              },
            )}
          >
            <FormField
              control={form.control}
              name='cache_enabled'
              render={({ field }) => (
                <FormItem className='flex items-center justify-between gap-4 rounded-lg border border-dashed p-3.5'>
                  <div className='space-y-0.5'>
                    <FormLabel>{t('enableCache')}</FormLabel>
                    <FormDescription>
                      {field.value
                        ? t('enableCacheDesc')
                        : t('cacheDisabledHint')}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      data-testid='cache-enabled-switch'
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </FormItem>
              )}
            />

            {watchedEnabled ? (
              <div
                data-testid='cache-summary-bar'
                className='flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-dashed bg-muted/40 px-3 py-2 text-xs'
              >
                <span className='text-muted-foreground'>
                  {t('cacheSummaryLabel')}
                </span>
                <span className='font-medium'>{summaryParts.join(' · ')}</span>
              </div>
            ) : null}

            {advancedError ? (
              <Alert variant='destructive' data-testid='cache-advanced-error'>
                <AlertDescription>{advancedError}</AlertDescription>
              </Alert>
            ) : null}

            <div
              className={cn(
                'space-y-4 transition-opacity',
                !watchedEnabled && 'pointer-events-none opacity-45',
              )}
            >
              {/* L1: Intent-based caching profile */}
              <div className='space-y-2.5'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='text-sm font-medium'>
                    {t('cachePresetLabel')}
                  </span>
                  <span className='text-xs text-muted-foreground'>
                    {t('cachePresetHint')}
                  </span>
                </div>
                <div
                  role='radiogroup'
                  aria-label={t('cachePresetLabel')}
                  className='grid gap-2 sm:grid-cols-3'
                >
                  {PRESET_OPTIONS.map((option) => {
                    const selected = activePreset === option.value;
                    return (
                      <button
                        key={option.value}
                        type='button'
                        role='radio'
                        aria-checked={selected}
                        disabled={!watchedEnabled}
                        data-testid={`cache-preset-${option.value}`}
                        onClick={() => handlePresetSelect(option.value)}
                        className={cn(
                          'flex flex-col items-start gap-1.5 rounded-lg border border-dashed p-3 text-left transition-colors disabled:pointer-events-none disabled:opacity-50',
                          selected
                            ? 'border-primary bg-primary/5'
                            : 'hover:bg-muted/40',
                        )}
                      >
                        <span className='flex w-full items-center justify-between gap-2'>
                          <span className='text-sm font-medium leading-none'>
                            {t(option.titleKey)}
                          </span>
                          {option.recommended ? (
                            <Badge variant='success'>
                              {t('cachePresetRecommended')}
                            </Badge>
                          ) : null}
                        </span>
                        <span className='text-xs text-muted-foreground leading-relaxed'>
                          {t(option.descKey)}
                        </span>
                      </button>
                    );
                  })}
                </div>

                {watchedEnabled && activePreset === 'custom' ? (
                  <div
                    data-testid='cache-custom-policy-box'
                    className='space-y-4 rounded-lg border border-dashed p-3.5'
                  >
                    <FormField
                      control={form.control}
                      name='cache_policy'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('cachePolicy')}</FormLabel>
                          <Select
                            disabled={!watchedEnabled}
                            value={field.value}
                            onValueChange={(value) => {
                              field.onChange(value);
                              if (value !== 'static') {
                                setCustomSelected(true);
                              }
                            }}
                          >
                            <FormControl>
                              <SelectTrigger
                                data-testid='cache-policy-select'
                                className='sm:max-w-xs'
                              >
                                <SelectValue />
                              </SelectTrigger>
                            </FormControl>
                            <SelectContent>
                              <SelectItem value='static'>
                                {t('policyStatic')}
                              </SelectItem>
                              <SelectItem value='all'>
                                {t('policyAll')}
                              </SelectItem>
                              <SelectItem value='suffix'>
                                {t('policySuffix')}
                              </SelectItem>
                              <SelectItem value='path_prefix'>
                                {t('policyPrefix')}
                              </SelectItem>
                              <SelectItem value='path_exact'>
                                {t('policyExact')}
                              </SelectItem>
                            </SelectContent>
                          </Select>
                          <FormDescription>{rulesHint}</FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    {watchedPolicy === 'all' ? (
                      <Alert>
                        <TriangleAlert />
                        <AlertTitle>{t('advancedRiskTitle')}</AlertTitle>
                        <AlertDescription>
                          {t('advancedRiskDesc')}
                        </AlertDescription>
                      </Alert>
                    ) : null}

                    {needsRules ? (
                      <FormField
                        control={form.control}
                        name='cache_rules_text'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('cacheRules')}</FormLabel>
                            <FormControl>
                              <Textarea
                                data-testid='cache-rules-textarea'
                                className='min-h-28 font-mono text-xs'
                                disabled={!watchedEnabled}
                                placeholder={rulesPlaceholder}
                                {...field}
                              />
                            </FormControl>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    ) : null}
                  </div>
                ) : null}

                {watchedEnabled && watchedScope === 'public_paths' ? (
                  <div className='rounded-lg border border-dashed p-3.5'>
                    <PathListField
                      label={t('cachePublicPaths')}
                      description={t('cachePublicPathsDesc')}
                      placeholder={t('cachePublicPathsPlaceholder')}
                      addLabel={t('cacheAddDirectory')}
                      disabled={!watchedEnabled}
                      values={watchedPublicPaths}
                      error={form.formState.errors.cache_public_paths?.message}
                      testIdPrefix='cache-public-path'
                      onChange={(next) =>
                        form.setValue('cache_public_paths', next, {
                          shouldDirty: true,
                          shouldValidate: true,
                        })
                      }
                      validate={(value) => validateCachePathRule(value, t)}
                      removeLabel={(path) => t('cacheRemovePath', { path })}
                      onDraftErrorChange={(hasErr) =>
                        setDraftErrorFlag('public_paths', hasErr)
                      }
                    />
                  </div>
                ) : null}
              </div>

              {/* L2: Orthogonal exclusions and query parameter rules */}
              <Collapsible
                open={rulesOpen}
                onOpenChange={setRulesOpen}
                className='overflow-hidden rounded-lg border border-dashed'
              >
                <CollapsibleTrigger asChild>
                  <button
                    type='button'
                    data-testid='cache-rules-toggle'
                    className='flex w-full items-center justify-between gap-3 px-3.5 py-3 text-left transition-colors hover:bg-muted/40'
                  >
                    <span className='flex min-w-0 flex-wrap items-center gap-2'>
                      <ChevronDown
                        className={cn(
                          'size-4 shrink-0 text-muted-foreground transition-transform',
                          rulesOpen && 'rotate-180',
                        )}
                      />
                      <span className='text-sm font-medium'>
                        {t('cacheTierRulesTitle')}
                      </span>
                      {rulesTierCount > 0 ? (
                        <Badge variant='info' data-testid='cache-rules-badge'>
                          {t('cacheTierRulesCount', { count: rulesTierCount })}
                        </Badge>
                      ) : null}
                    </span>
                    <span className='hidden shrink-0 text-xs text-muted-foreground sm:inline'>
                      {t('cacheTierRulesSummary')}
                    </span>
                  </button>
                </CollapsibleTrigger>
                <CollapsibleContent className='space-y-4 border-t border-dashed p-4'>
                  <PathListField
                    label={t('cacheExcludePaths')}
                    description={t('cacheExcludePathsDesc')}
                    placeholder={t('cacheExcludePathsPlaceholder')}
                    addLabel={t('cacheAddRule')}
                    disabled={!watchedEnabled}
                    values={watchedExcludePaths}
                    error={form.formState.errors.cache_exclude_paths?.message}
                    testIdPrefix='cache-exclude-path'
                    onChange={(next) =>
                      form.setValue('cache_exclude_paths', next, {
                        shouldDirty: true,
                        shouldValidate: true,
                      })
                    }
                    validate={(value) => validateCachePathRule(value, t)}
                    removeLabel={(path) => t('cacheRemovePath', { path })}
                    onDraftErrorChange={(hasErr) =>
                      setDraftErrorFlag('exclude_paths', hasErr)
                    }
                  />

                  <CacheQueryKeyField
                    cacheEnabled={watchedEnabled}
                    state={advancedState}
                    onChange={(patch) =>
                      form.setValue(
                        'cache_advanced',
                        { ...form.getValues('cache_advanced'), ...patch },
                        { shouldDirty: true, shouldValidate: true },
                      )
                    }
                    onDraftErrorChange={setDraftErrorFlag}
                  />
                </CollapsibleContent>
              </Collapsible>

              {/* L3: Security and expert options */}
              <Collapsible
                open={expertOpen}
                onOpenChange={setExpertOpen}
                className='overflow-hidden rounded-lg border border-dashed'
              >
                <CollapsibleTrigger asChild>
                  <button
                    type='button'
                    data-testid='cache-advanced-toggle'
                    className='flex w-full items-center justify-between gap-3 px-3.5 py-3 text-left transition-colors hover:bg-muted/40'
                  >
                    <span className='flex min-w-0 flex-wrap items-center gap-2'>
                      <ChevronDown
                        className={cn(
                          'size-4 shrink-0 text-muted-foreground transition-transform',
                          expertOpen && 'rotate-180',
                        )}
                      />
                      <span className='text-sm font-medium'>
                        {t('cacheTierExpertTitle')}
                      </span>
                      {expertTierCount > 0 ? (
                        <Badge variant='info' data-testid='cache-expert-badge'>
                          {t('cacheTierExpertCount', {
                            count: expertTierCount,
                          })}
                        </Badge>
                      ) : null}
                    </span>
                    <span className='hidden shrink-0 text-xs text-muted-foreground sm:inline'>
                      {t('cacheTierExpertSummary')}
                    </span>
                  </button>
                </CollapsibleTrigger>
                <CollapsibleContent className='space-y-4 border-t border-dashed p-4'>
                  <FormField
                    control={form.control}
                    name='cache_share_scope'
                    render={({ field }) => (
                      <FormItem className='space-y-2'>
                        <FormLabel>{t('cacheShareScope')}</FormLabel>
                        <FormControl>
                          <div
                            role='radiogroup'
                            aria-label={t('cacheShareScope')}
                            className='grid gap-2'
                          >
                            {SHARE_SCOPE_OPTIONS.map((option) => {
                              const selected = field.value === option.value;
                              return (
                                <button
                                  key={option.value}
                                  type='button'
                                  role='radio'
                                  aria-checked={selected}
                                  disabled={!watchedEnabled}
                                  data-testid={`cache-share-scope-${option.value}`}
                                  onClick={() => {
                                    field.onChange(option.value);
                                    if (option.value === 'edge_protected') {
                                      setCustomSelected(true);
                                    }
                                  }}
                                  className={cn(
                                    'flex items-start gap-3 rounded-lg border border-dashed p-3 text-left transition-colors disabled:pointer-events-none disabled:opacity-50',
                                    selected
                                      ? 'border-primary bg-primary/5'
                                      : 'hover:bg-muted/40',
                                  )}
                                >
                                  <span
                                    aria-hidden='true'
                                    className={cn(
                                      'mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border',
                                      selected
                                        ? 'border-primary'
                                        : 'border-muted-foreground/50',
                                    )}
                                  >
                                    {selected ? (
                                      <span className='size-2 rounded-full bg-primary' />
                                    ) : null}
                                  </span>
                                  <span className='space-y-0.5'>
                                    <span className='block text-sm font-medium leading-none'>
                                      {t(option.titleKey)}
                                    </span>
                                    <span className='block text-xs text-muted-foreground leading-relaxed'>
                                      {t(option.descKey)}
                                    </span>
                                  </span>
                                </button>
                              );
                            })}
                          </div>
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  {watchedEnabled && watchedScope === 'edge_protected' ? (
                    <Alert data-testid='cache-protected-notice'>
                      <ShieldCheck />
                      <AlertTitle>{t('cacheProtectedNoticeTitle')}</AlertTitle>
                      <AlertDescription>
                        {t('cacheProtectedNoticeDesc')}
                      </AlertDescription>
                    </Alert>
                  ) : null}

                  <CacheExpertFields
                    cacheEnabled={watchedEnabled}
                    state={advancedState}
                    onChange={(patch) =>
                      form.setValue(
                        'cache_advanced',
                        { ...form.getValues('cache_advanced'), ...patch },
                        { shouldDirty: true, shouldValidate: true },
                      )
                    }
                    onDraftErrorChange={setDraftErrorFlag}
                  />
                </CollapsibleContent>
              </Collapsible>
            </div>
          </form>
        </Form>
      </SectionShell>
      <CachePurgeCard route={route} advanced={rulesOpen || expertOpen} />
    </div>
  );
}
