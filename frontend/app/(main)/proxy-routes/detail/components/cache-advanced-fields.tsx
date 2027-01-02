'use client';

import { useEffect, useRef, useState } from 'react';
import { Eye, EyeOff, KeyRound, Plus, Sparkles, X } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import type { CacheQueryMode } from '@/lib/services/openflare';

import {
  type TranslateFn,
  validateCachePathRule,
} from '../../components/helpers';
import { PathListField } from './cache-path-list-field';

const FORBIDDEN_VARY_HEADERS = new Set([
  '*',
  'cookie',
  'authorization',
  'proxy-authorization',
  'x-real-ip',
  'x-forwarded-for',
  'forwarded',
  'user-agent',
]);

const QUERY_PARAM_PATTERN = /^[A-Za-z0-9_.-]+\*?$/;
const HEADER_TOKEN_PATTERN = /^[A-Za-z0-9-]+$/;
const SIGNED_PARAM_PATTERN = /^[A-Za-z0-9_.-]{1,64}$/;
const MARKETING_PARAMS_PRESET = ['utm_*', 'fbclid', 'gclid'];
const MAX_QUERY_PARAMS = 64;
const MAX_EXTRA_VARY_HEADERS = 8;
const MAX_SIGNED_URL_PATHS = 32;

export interface CacheAdvancedFormState {
  query_mode: CacheQueryMode;
  query_params: string[];
  extra_vary_headers: string[];
  signed_url_enabled: boolean;
  signed_url_secret: string;
  signed_url_has_secret: boolean;
  signed_url_paths: string[];
  signed_url_sign_param: string;
  signed_url_expires_param: string;
  signed_url_bind_client_ip: boolean;
  signed_url_clock_skew_sec: number;
}

interface CacheTierFieldsProps {
  cacheEnabled: boolean;
  state: CacheAdvancedFormState;
  onChange: (patch: Partial<CacheAdvancedFormState>) => void;
  onDraftErrorChange?: (source: string, hasError: boolean) => void;
}

/** Returns which disclosure tier owns the current advanced validation error. */
export function getCacheAdvancedErrorTier(
  cacheEnabled: boolean,
  state: CacheAdvancedFormState,
): 'rules' | 'expert' | null {
  const queryModeList =
    state.query_mode === 'ignore_list' || state.query_mode === 'include_list';
  if (
    cacheEnabled &&
    ((queryModeList && state.query_params.length === 0) ||
      state.query_params.length > MAX_QUERY_PARAMS ||
      state.query_params.some(
        (v) => !QUERY_PARAM_PATTERN.test(v) || v.length > 64,
      ))
  ) {
    return 'rules';
  }
  if (
    cacheEnabled &&
    (state.extra_vary_headers.length > MAX_EXTRA_VARY_HEADERS ||
      state.extra_vary_headers.some(
        (v) =>
          FORBIDDEN_VARY_HEADERS.has(v.toLowerCase()) ||
          !HEADER_TOKEN_PATTERN.test(v) ||
          v.length > 64,
      ))
  ) {
    return 'expert';
  }
  if (!state.signed_url_enabled) {
    return null;
  }
  const secret = state.signed_url_secret.trim();
  if (!secret && !state.signed_url_has_secret) {
    return 'expert';
  }
  if (secret) {
    const bytes = new TextEncoder().encode(secret).length;
    if (bytes < 16 || bytes > 256 || /\s/.test(secret)) {
      return 'expert';
    }
  }
  if (state.signed_url_paths.length > MAX_SIGNED_URL_PATHS) {
    return 'expert';
  }
  const signParam = state.signed_url_sign_param.trim() || 'sign';
  const expiresParam = state.signed_url_expires_param.trim() || 'expires';
  if (
    !SIGNED_PARAM_PATTERN.test(signParam) ||
    !SIGNED_PARAM_PATTERN.test(expiresParam) ||
    signParam === expiresParam
  ) {
    return 'expert';
  }
  return null;
}

/** Mirrors backend normalizeCacheKeyConfig / normalizeSignedURLConfig validation. */
export function validateCacheAdvancedState(
  cacheEnabled: boolean,
  state: CacheAdvancedFormState,
  t: TranslateFn,
): string | null {
  const queryModeList =
    state.query_mode === 'ignore_list' || state.query_mode === 'include_list';
  if (cacheEnabled && queryModeList && state.query_params.length === 0) {
    return t('cacheQueryParamsRequired');
  }
  if (
    cacheEnabled &&
    (state.query_params.length > MAX_QUERY_PARAMS ||
      state.query_params.some(
        (v) => !QUERY_PARAM_PATTERN.test(v) || v.length > 64,
      ))
  ) {
    return t('cacheQueryParamInvalid');
  }
  if (
    cacheEnabled &&
    (state.extra_vary_headers.length > MAX_EXTRA_VARY_HEADERS ||
      state.extra_vary_headers.some(
        (v) =>
          FORBIDDEN_VARY_HEADERS.has(v.toLowerCase()) ||
          !HEADER_TOKEN_PATTERN.test(v) ||
          v.length > 64,
      ))
  ) {
    return t('cacheExtraVaryInvalid');
  }
  if (!state.signed_url_enabled) {
    return null;
  }
  if (!state.signed_url_secret.trim() && !state.signed_url_has_secret) {
    return t('signedUrlSecretRequired');
  }
  const secret = state.signed_url_secret.trim();
  if (secret) {
    const bytes = new TextEncoder().encode(secret).length;
    if (bytes < 16 || bytes > 256 || /\s/.test(secret)) {
      return t('signedUrlSecretInvalid');
    }
  }
  if (state.signed_url_paths.length > MAX_SIGNED_URL_PATHS) {
    return t('signedUrlPathsTooMany');
  }
  const signParam = state.signed_url_sign_param.trim() || 'sign';
  const expiresParam = state.signed_url_expires_param.trim() || 'expires';
  if (
    !SIGNED_PARAM_PATTERN.test(signParam) ||
    !SIGNED_PARAM_PATTERN.test(expiresParam) ||
    signParam === expiresParam
  ) {
    return t('signedUrlParamsInvalid');
  }
  return null;
}

function generateHexSecret(): string {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

function ChipListEditor({
  label,
  description,
  placeholder,
  addLabel,
  values,
  disabled,
  testIdPrefix,
  presetLabel,
  onPreset,
  validate,
  onChange,
  onDraftErrorChange,
}: {
  label: string;
  description: string;
  placeholder: string;
  addLabel: string;
  values: string[];
  disabled: boolean;
  testIdPrefix: string;
  presetLabel?: string;
  onPreset?: () => void;
  validate: (value: string) => string | null;
  onChange: (next: string[]) => void;
  onDraftErrorChange?: (hasError: boolean) => void;
}) {
  const [draft, setDraft] = useState('');
  const [draftError, setDraftError] = useState<string | null>(null);
  const onDraftErrorChangeRef = useRef(onDraftErrorChange);

  useEffect(() => {
    onDraftErrorChangeRef.current = onDraftErrorChange;
  });

  useEffect(() => {
    return () => {
      onDraftErrorChangeRef.current?.(false);
    };
  }, []);

  const setErr = (next: string | null) => {
    setDraftError(next);
    onDraftErrorChange?.(next !== null);
  };

  const commit = () => {
    const trimmed = draft.trim();
    if (!trimmed) {
      if (draftError) setErr(null);
      return;
    }
    const err = validate(trimmed);
    if (err) {
      setErr(err);
      return;
    }
    setErr(null);
    if (!values.includes(trimmed)) {
      onChange([...values, trimmed]);
    }
    setDraft('');
  };

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='space-y-0.5'>
          <div className='text-sm font-medium leading-none'>{label}</div>
          <p className='text-xs text-muted-foreground'>{description}</p>
        </div>
        {onPreset && presetLabel ? (
          <Button
            type='button'
            variant='dashed'
            size='xs'
            disabled={disabled}
            data-testid={`${testIdPrefix}-preset`}
            onClick={onPreset}
          >
            <Sparkles className='size-3' aria-hidden='true' />
            {presetLabel}
          </Button>
        ) : null}
      </div>
      {values.length > 0 ? (
        <div className='flex flex-wrap items-center gap-1.5'>
          {values.map((item, idx) => (
            <span
              key={item}
              data-testid={`${testIdPrefix}-chip-${idx}`}
              className='inline-flex items-center gap-1 rounded-md border border-dashed bg-muted/40 px-2 py-0.5 font-mono text-xs'
            >
              <span>{item}</span>
              <button
                type='button'
                disabled={disabled}
                aria-label={item}
                data-testid={`${testIdPrefix}-remove-${idx}`}
                onClick={() => onChange(values.filter((v) => v !== item))}
                className='text-muted-foreground hover:text-foreground disabled:opacity-50'
              >
                <X className='size-3' />
              </button>
            </span>
          ))}
        </div>
      ) : null}
      <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
        <Input
          value={draft}
          disabled={disabled}
          data-testid={`${testIdPrefix}-input`}
          placeholder={placeholder}
          className='font-mono text-xs sm:max-w-xs'
          onChange={(e) => {
            setDraft(e.target.value);
            if (draftError) setErr(null);
          }}
          onBlur={commit}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              commit();
            }
          }}
        />
        <Button
          type='button'
          variant='dashed'
          size='sm'
          disabled={disabled}
          data-testid={`${testIdPrefix}-add`}
          onClick={commit}
        >
          <Plus className='size-3.5' aria-hidden='true' />
          {addLabel}
        </Button>
      </div>
      {draftError ? (
        <p
          data-testid={`${testIdPrefix}-error`}
          className='text-xs font-medium text-destructive'
        >
          {draftError}
        </p>
      ) : null}
    </div>
  );
}

export function CacheQueryKeyField({
  cacheEnabled,
  state,
  onChange,
  onDraftErrorChange,
}: CacheTierFieldsProps) {
  const t = useTranslations('proxyRoutes');
  const listQueryMode =
    state.query_mode === 'ignore_list' || state.query_mode === 'include_list';

  return (
    <div className='space-y-3 border-t border-dashed pt-4'>
      <div className='space-y-0.5'>
        <div className='text-sm font-medium'>{t('cacheQueryKeyTitle')}</div>
        <p className='text-xs text-muted-foreground'>
          {t('cacheQueryKeyDesc')}
        </p>
      </div>

      <div className='space-y-1.5'>
        <Label htmlFor='cache-query-mode'>{t('cacheQueryMode')}</Label>
        <Select
          disabled={!cacheEnabled}
          value={state.query_mode}
          onValueChange={(value) =>
            onChange({ query_mode: value as CacheQueryMode })
          }
        >
          <SelectTrigger
            id='cache-query-mode'
            data-testid='cache-query-mode'
            className='sm:max-w-xs'
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value='include_all'>
              {t('cacheQueryModeIncludeAll')}
            </SelectItem>
            <SelectItem value='ignore_all'>
              {t('cacheQueryModeIgnoreAll')}
            </SelectItem>
            <SelectItem value='ignore_list'>
              {t('cacheQueryModeIgnoreList')}
            </SelectItem>
            <SelectItem value='include_list'>
              {t('cacheQueryModeIncludeList')}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>

      {listQueryMode ? (
        <ChipListEditor
          label={t('cacheQueryParams')}
          description={t('cacheQueryParamsDesc')}
          placeholder='utm_*'
          addLabel={t('cacheAddParam')}
          values={state.query_params}
          disabled={!cacheEnabled}
          testIdPrefix='cache-query-param'
          presetLabel={
            state.query_mode === 'ignore_list'
              ? t('cacheQueryMarketingPreset')
              : undefined
          }
          onPreset={
            state.query_mode === 'ignore_list'
              ? () => {
                  const merged = Array.from(
                    new Set([
                      ...state.query_params,
                      ...MARKETING_PARAMS_PRESET,
                    ]),
                  );
                  onChange({ query_params: merged });
                }
              : undefined
          }
          validate={(v) =>
            QUERY_PARAM_PATTERN.test(v) && v.length <= 64
              ? null
              : t('cacheQueryParamInvalid')
          }
          onChange={(next) => onChange({ query_params: next })}
          onDraftErrorChange={(hasErr) =>
            onDraftErrorChange?.('query_param', hasErr)
          }
        />
      ) : null}
    </div>
  );
}

export function CacheExpertFields({
  cacheEnabled,
  state,
  onChange,
  onDraftErrorChange,
}: CacheTierFieldsProps) {
  const t = useTranslations('proxyRoutes');
  const [showSecret, setShowSecret] = useState(false);

  return (
    <div className='space-y-4'>
      <div className='border-t border-dashed pt-4'>
        <ChipListEditor
          label={t('cacheExtraVary')}
          description={t('cacheExtraVaryDesc')}
          placeholder='x-device-class'
          addLabel={t('cacheAddHeader')}
          values={state.extra_vary_headers}
          disabled={!cacheEnabled}
          testIdPrefix='cache-extra-vary'
          validate={(v) => {
            const lower = v.toLowerCase();
            if (
              FORBIDDEN_VARY_HEADERS.has(lower) ||
              !HEADER_TOKEN_PATTERN.test(lower) ||
              lower.length > 64
            ) {
              return t('cacheExtraVaryInvalid');
            }
            return null;
          }}
          onChange={(next) =>
            onChange({
              extra_vary_headers: Array.from(
                new Set(next.map((h) => h.toLowerCase())),
              ),
            })
          }
          onDraftErrorChange={(hasErr) =>
            onDraftErrorChange?.('extra_vary', hasErr)
          }
        />
      </div>

      <div className='space-y-4 rounded-lg border border-dashed p-3.5'>
        <div className='flex items-start justify-between gap-3'>
          <div className='space-y-0.5'>
            <div className='text-sm font-medium'>{t('signedUrlTitle')}</div>
            <p className='text-xs text-muted-foreground'>
              {t('signedUrlDesc')}
            </p>
          </div>
          <Switch
            data-testid='cache-signed-url-enabled'
            checked={state.signed_url_enabled}
            onCheckedChange={(checked) =>
              onChange({ signed_url_enabled: checked })
            }
          />
        </div>

        {state.signed_url_enabled ? (
          <div className='space-y-4 border-t border-dashed pt-3'>
            <div className='space-y-1.5'>
              <Label htmlFor='signed-url-secret'>{t('signedUrlSecret')}</Label>
              <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
                <div className='relative flex-1'>
                  <Input
                    id='signed-url-secret'
                    type={showSecret ? 'text' : 'password'}
                    data-testid='cache-signed-url-secret'
                    value={state.signed_url_secret}
                    className='pr-9 font-mono text-xs'
                    placeholder={
                      state.signed_url_has_secret
                        ? t('signedUrlSecretKeep')
                        : t('signedUrlSecretPlaceholder')
                    }
                    onChange={(e) =>
                      onChange({ signed_url_secret: e.target.value })
                    }
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    aria-label={t('signedUrlToggleSecret')}
                    onClick={() => setShowSecret((v) => !v)}
                    className='absolute top-1/2 right-1 size-7 -translate-y-1/2 text-muted-foreground'
                  >
                    {showSecret ? (
                      <EyeOff className='size-3.5' />
                    ) : (
                      <Eye className='size-3.5' />
                    )}
                  </Button>
                </div>
                <Button
                  type='button'
                  variant='dashed'
                  size='sm'
                  data-testid='cache-signed-url-generate'
                  onClick={() => {
                    onChange({ signed_url_secret: generateHexSecret() });
                    setShowSecret(true);
                  }}
                >
                  <KeyRound className='size-3.5' aria-hidden='true' />
                  {t('signedUrlGenerateSecret')}
                </Button>
              </div>
              <p className='font-mono text-xs text-muted-foreground'>
                {t('signedUrlFormulaHint')}
              </p>
            </div>

            <PathListField
              label={t('signedUrlPaths')}
              description={t('signedUrlPathsDesc')}
              placeholder='/downloads/'
              addLabel={t('cacheAddDirectory')}
              disabled={false}
              values={state.signed_url_paths}
              testIdPrefix='cache-signed-url-path'
              onChange={(next) => onChange({ signed_url_paths: next })}
              validate={(value) => validateCachePathRule(value, t)}
              removeLabel={(path) => t('cacheRemovePath', { path })}
              onDraftErrorChange={(hasErr) =>
                onDraftErrorChange?.('signed_url_path', hasErr)
              }
            />

            <div className='grid gap-3 sm:grid-cols-3'>
              <div className='space-y-1.5'>
                <Label htmlFor='signed-url-sign-param'>
                  {t('signedUrlSignParam')}
                </Label>
                <Input
                  id='signed-url-sign-param'
                  data-testid='cache-signed-url-sign-param'
                  value={state.signed_url_sign_param}
                  className='font-mono text-xs'
                  placeholder='sign'
                  onChange={(e) =>
                    onChange({ signed_url_sign_param: e.target.value })
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='signed-url-expires-param'>
                  {t('signedUrlExpiresParam')}
                </Label>
                <Input
                  id='signed-url-expires-param'
                  data-testid='cache-signed-url-expires-param'
                  value={state.signed_url_expires_param}
                  className='font-mono text-xs'
                  placeholder='expires'
                  onChange={(e) =>
                    onChange({ signed_url_expires_param: e.target.value })
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='signed-url-clock-skew'>
                  {t('signedUrlClockSkew')}
                </Label>
                <Input
                  id='signed-url-clock-skew'
                  type='number'
                  min={0}
                  max={300}
                  data-testid='cache-signed-url-clock-skew'
                  value={state.signed_url_clock_skew_sec}
                  className='tabular-nums text-xs'
                  onChange={(e) =>
                    onChange({
                      signed_url_clock_skew_sec: Math.max(
                        0,
                        Math.min(300, Number(e.target.value) || 0),
                      ),
                    })
                  }
                />
              </div>
            </div>

            <div className='flex items-center justify-between rounded-md border border-dashed p-3'>
              <div className='space-y-0.5'>
                <div className='text-sm font-medium leading-none'>
                  {t('signedUrlBindClientIP')}
                </div>
                <p className='text-xs text-muted-foreground'>
                  {t('signedUrlBindClientIPDesc')}
                </p>
              </div>
              <Switch
                data-testid='cache-signed-url-bind-ip'
                checked={state.signed_url_bind_client_ip}
                onCheckedChange={(checked) =>
                  onChange({ signed_url_bind_client_ip: checked })
                }
              />
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}
