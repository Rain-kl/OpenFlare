'use client';

import { useMemo } from 'react';
import { zodResolver } from '@hookform/resolvers/zod';
import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useForm } from 'react-hook-form';
import { toast } from 'sonner';
import { z } from 'zod';

import { ErrorInline } from '@/components/common/state-feedback';
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { services } from '@/lib/services';
import type {
  ProxyRouteItem,
  ProxyRouteMutationPayload,
} from '@/lib/services/openflare';

import { linesFromTextarea } from '../../components/helpers';
import { proxyRouteFormIds } from '../helpers';
import { useRouteSectionSave } from '../hooks/use-route-section-save';
import { SectionShell } from './section-shell';

const authFields = z.object({
  auth_mode: z.enum(['none', 'basic', 'site', 'oidc']),
  site_auth_ttl_hours: z.string(),
  basic_auth_username: z.string(),
  basic_auth_password: z.string(),
  oidc_source_id: z.string(),
  oidc_scope: z.enum(['all', 'restricted']),
  confirm_source_switch: z.boolean(),
  subjects: z.string(),
  emails: z.string(),
});

type AuthValues = z.infer<typeof authFields>;
const oidcLists = ['subjects', 'emails'] as const;

function resolveAuthMode(route: ProxyRouteItem): AuthValues['auth_mode'] {
  if (route.site_oidc?.source_id) return 'oidc';
  if ((route.site_auth_ttl_hours ?? 0) > 0) return 'site';
  return route.basic_auth_enabled ? 'basic' : 'none';
}

function authPayload(
  values: AuthValues,
  wasOIDC: boolean,
): Partial<ProxyRouteMutationPayload> {
  const mode = values.auth_mode;
  const useCredentials = mode === 'basic' || mode === 'site';
  const payload: Partial<ProxyRouteMutationPayload> = {
    basic_auth_enabled: mode === 'basic',
    site_auth_ttl_hours:
      mode === 'site' || mode === 'oidc'
        ? Number(values.site_auth_ttl_hours)
        : 0,
    basic_auth_username: useCredentials
      ? values.basic_auth_username.trim()
      : '',
    basic_auth_password: useCredentials
      ? values.basic_auth_password.trim()
      : '',
  };
  if (mode === 'oidc') {
    payload.site_oidc = {
      source_id: Number(values.oidc_source_id),
      subjects:
        values.oidc_scope === 'all' ? [] : linesFromTextarea(values.subjects),
      emails:
        values.oidc_scope === 'all' ? [] : linesFromTextarea(values.emails),
    };
  } else if (wasOIDC) {
    payload.site_oidc = { source_id: 0, subjects: [], emails: [] };
  }
  return payload;
}

interface AuthSectionProps {
  route: ProxyRouteItem;
  onRouteUpdate: (route: ProxyRouteItem) => void;
  onSavingChange?: (saving: boolean) => void;
}

export function AuthSection({
  route,
  onRouteUpdate,
  onSavingChange,
}: AuthSectionProps) {
  const t = useTranslations('proxyRoutes');
  const authSchema = authFields.superRefine((value, context) => {
    if (value.auth_mode === 'none') {
      return;
    }
    if (value.auth_mode === 'site' || value.auth_mode === 'oidc') {
      if (!route.enable_https) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['auth_mode'],
          message: t('siteAuthRequiresHTTPS'),
        });
      }
      const ttl = Number(value.site_auth_ttl_hours);
      if (!Number.isInteger(ttl) || ttl < 1 || ttl > 720) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['site_auth_ttl_hours'],
          message: t('siteAuthTTLInvalid'),
        });
      }
    }
    if (value.auth_mode === 'oidc') {
      if (!value.oidc_source_id) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['oidc_source_id'],
          message: t('oidcSelectSource'),
        });
      }
      if (
        value.oidc_scope === 'restricted' &&
        linesFromTextarea(value.subjects).length === 0 &&
        linesFromTextarea(value.emails).length === 0
      ) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          path: ['oidc_scope'],
          message: t('oidcScopeRestrictedRequired'),
        });
      }
      return;
    }
    if (!value.basic_auth_username.trim()) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        path: ['basic_auth_username'],
        message: t('validation.enterUsername'),
      });
    }
    if (!value.basic_auth_password.trim()) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        path: ['basic_auth_password'],
        message: t('validation.enterPassword'),
      });
    }
  });
  const { saving, save } = useRouteSectionSave(
    route,
    onRouteUpdate,
    onSavingChange,
  );

  const savedValues = useMemo<AuthValues>(
    () => ({
      auth_mode: resolveAuthMode(route),
      site_auth_ttl_hours: String(route.site_auth_ttl_hours || 24),
      basic_auth_username: route.basic_auth_username || '',
      basic_auth_password: route.basic_auth_password || '',
      oidc_source_id: route.site_oidc?.source_id
        ? String(route.site_oidc.source_id)
        : '',
      oidc_scope:
        route.site_oidc?.source_id &&
        (route.site_oidc.subjects?.length ?? 0) === 0 &&
        (route.site_oidc.emails?.length ?? 0) === 0
          ? 'all'
          : 'restricted',
      confirm_source_switch: false,
      subjects: route.site_oidc?.subjects?.join('\n') ?? '',
      emails: route.site_oidc?.emails?.join('\n') ?? '',
    }),
    [route],
  );
  const form = useForm<AuthValues>({
    resolver: zodResolver(authSchema),
    values: savedValues,
  });

  const authMode = form.watch('auth_mode');
  const sourceId = form.watch('oidc_source_id');
  const oidcScope = form.watch('oidc_scope');
  const subjectsValue = form.watch('subjects');
  const emailsValue = form.watch('emails');
  const sourceQuery = useQuery({
    queryKey: ['auth', 'sources'],
    queryFn: () => services.adminAuthSource.listAuthSources(),
    enabled: authMode === 'oidc',
    select: (sources) =>
      sources?.filter((source) => source.is_active && source.type === 'oidc'),
  });
  const sources = sourceQuery.data ?? [];
  const selectedSource = sources.find(
    (source) => String(source.id) === sourceId,
  );
  const sourceAvailable = Boolean(selectedSource);
  const hasAllowlistEntries =
    linesFromTextarea(subjectsValue).length > 0 ||
    linesFromTextarea(emailsValue).length > 0;
  const requiresSwitchConfirm =
    authMode === 'oidc' &&
    savedValues.auth_mode === 'oidc' &&
    Boolean(sourceId) &&
    sourceId !== savedValues.oidc_source_id &&
    oidcScope === 'restricted' &&
    hasAllowlistEntries;

  return (
    <SectionShell
      title={t('auth')}
      description={t('authDesc')}
      formId={proxyRouteFormIds.auth}
      saving={saving}
    >
      <Form {...form}>
        <form
          id={proxyRouteFormIds.auth}
          data-testid='route-auth-form'
          className='space-y-5'
          onSubmit={form.handleSubmit(
            async (values) => {
              const payload = authPayload(
                values,
                savedValues.auth_mode === 'oidc',
              );
              if (payload.site_oidc?.source_id) {
                let invalid = !sourceAvailable || sourceQuery.isError;
                if (requiresSwitchConfirm && !values.confirm_source_switch) {
                  form.setError('confirm_source_switch', {
                    message: t('oidcSwitchConfirmRequired'),
                  });
                  invalid = true;
                }
                if (values.oidc_scope === 'restricted') {
                  for (const name of oidcLists) {
                    if (payload.site_oidc[name].length > 100) {
                      form.setError(name, { message: t('oidcListLimit') });
                      invalid = true;
                    }
                  }
                }
                if (invalid) {
                  toast.error(t('authFormInvalid'));
                  return;
                }
              }
              await save(payload, t('authSaved'));
            },
            () => {
              toast.error(t('authFormInvalid'));
            },
          )}
        >
          <FormField
            control={form.control}
            name='auth_mode'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('authMode')}</FormLabel>
                <Select
                  value={field.value}
                  onValueChange={(mode) => {
                    field.onChange(mode);
                    if (mode === 'none') {
                      form.setValue('basic_auth_username', '');
                      form.setValue('basic_auth_password', '');
                    }
                  }}
                >
                  <FormControl>
                    <SelectTrigger
                      data-testid='route-auth-mode'
                      ref={field.ref}
                    >
                      <SelectValue />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem
                        value='none'
                        data-testid='route-auth-mode-none'
                      >
                        {t('authNone')}
                      </SelectItem>
                      <SelectItem
                        value='basic'
                        data-testid='route-auth-mode-basic'
                      >
                        {t('basicAuth')}
                      </SelectItem>
                      <SelectItem
                        value='site'
                        data-testid='route-auth-mode-site'
                      >
                        {t('siteAuth')}
                      </SelectItem>
                      <SelectItem
                        value='oidc'
                        data-testid='route-auth-mode-oidc'
                      >
                        {t('oidcAuth')}
                      </SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormMessage />
              </FormItem>
            )}
          />

          {authMode === 'oidc' && (
            <>
              <FormField
                control={form.control}
                name='oidc_source_id'
                render={({ field }) => (
                  <FormItem className='grid-cols-1'>
                    <FormLabel>{t('oidcSource')}</FormLabel>
                    <Select
                      value={sourceAvailable ? field.value : ''}
                      onValueChange={(id) => {
                        // The native select emits an empty value while async options mount.
                        if (id) {
                          field.onChange(id);
                          form.setValue('confirm_source_switch', false);
                          form.clearErrors('confirm_source_switch');
                        }
                      }}
                      disabled={sourceQuery.isError || !sources.length}
                    >
                      <FormControl>
                        <SelectTrigger
                          ref={field.ref}
                          className='max-w-full'
                          data-testid='route-oidc-source'
                        >
                          <SelectValue
                            placeholder={
                              sourceQuery.isPending
                                ? t('oidcLoading')
                                : t('oidcSelectSource')
                            }
                          />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent>
                        <SelectGroup>
                          {sources.map((source) => (
                            <SelectItem
                              key={source.id}
                              value={String(source.id)}
                              data-testid={`route-oidc-source-${source.id}`}
                            >
                              {source.display_name || source.name}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    {sourceQuery.isError && (
                      <ErrorInline
                        message={t('oidcLoadFailed')}
                        onRetry={() => void sourceQuery.refetch()}
                      />
                    )}
                    {sourceQuery.isSuccess && sourceId && !sourceAvailable && (
                      <FormDescription
                        role='alert'
                        data-testid='route-oidc-unavailable'
                      >
                        {t('oidcUnavailable', { id: sourceId })}
                      </FormDescription>
                    )}
                    {sourceQuery.isSuccess && !sourceId && !sources.length && (
                      <FormDescription>{t('oidcNoSources')}</FormDescription>
                    )}
                    {sources.length > 0 && <FormMessage />}
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='oidc_scope'
                render={({ field }) => (
                  <FormItem className='grid-cols-1'>
                    <FormLabel>{t('oidcScope')}</FormLabel>
                    <Select
                      value={field.value}
                      onValueChange={(val) => {
                        field.onChange(val);
                        form.clearErrors('oidc_scope');
                      }}
                    >
                      <FormControl>
                        <SelectTrigger
                          ref={field.ref}
                          data-testid='route-oidc-scope'
                        >
                          <SelectValue />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent>
                        <SelectGroup>
                          <SelectItem
                            value='all'
                            data-testid='route-oidc-scope-all'
                          >
                            {t('oidcScopeAll')}
                          </SelectItem>
                          <SelectItem
                            value='restricted'
                            data-testid='route-oidc-scope-restricted'
                          >
                            {t('oidcScopeRestricted')}
                          </SelectItem>
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {oidcScope === 'all'
                        ? t('oidcScopeAllHint')
                        : t('oidcAccess')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {requiresSwitchConfirm && (
                <FormField
                  control={form.control}
                  name='confirm_source_switch'
                  render={({ field }) => (
                    <FormItem className='rounded-lg border border-dashed border-warning/50 bg-warning/5 p-3'>
                      <FormDescription className='text-foreground'>
                        {t('oidcSwitchConfirmTitle', {
                          from: savedValues.oidc_source_id,
                          to:
                            selectedSource?.display_name ||
                            selectedSource?.name ||
                            sourceId,
                        })}
                      </FormDescription>
                      <div className='flex items-center gap-2 pt-1'>
                        <FormControl>
                          <Checkbox
                            data-testid='route-oidc-confirm-switch'
                            checked={field.value}
                            onCheckedChange={(checked) => {
                              field.onChange(checked === true);
                              form.clearErrors('confirm_source_switch');
                            }}
                          />
                        </FormControl>
                        <FormLabel className='font-normal'>
                          {t('oidcSwitchConfirmLabel')}
                        </FormLabel>
                      </div>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              {oidcScope === 'restricted' &&
                oidcLists.map((name) => (
                  <FormField
                    key={name}
                    control={form.control}
                    name={name}
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {name === 'subjects'
                            ? t('oidcSubjects')
                            : t('oidcEmails')}
                        </FormLabel>
                        <FormControl>
                          <Textarea
                            {...field}
                            data-testid={`route-oidc-${name}`}
                            spellCheck={false}
                            className='max-h-48'
                          />
                        </FormControl>
                        <FormDescription>{t('oidcListHint')}</FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                ))}
            </>
          )}
          {authMode === 'basic' || authMode === 'site' ? (
            <>
              <FormField
                control={form.control}
                name='basic_auth_username'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('username')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder='admin'
                        data-testid='route-auth-username'
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='basic_auth_password'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('password')}</FormLabel>
                    <FormControl>
                      <Input
                        type='password'
                        autoComplete='new-password'
                        data-testid='route-auth-password'
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </>
          ) : null}
          {(authMode === 'site' || authMode === 'oidc') && (
            <FormField
              control={form.control}
              name='site_auth_ttl_hours'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('siteAuthTTL')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      data-testid='route-auth-ttl'
                      min={1}
                      max={720}
                      step={1}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>{t('siteAuthTTLDesc')}</FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
        </form>
      </Form>
    </SectionShell>
  );
}
