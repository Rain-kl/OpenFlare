'use client';

import { useState } from 'react';
import { Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ConfirmDialog, SectionCard } from '@/components/common';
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
import { Spinner } from '@/components/ui/spinner';
import {
  ProxyRouteService,
  type CachePurgeMode,
  type ProxyRouteItem,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import {
  hasCachePathTraversal,
  isCachePathTooLong,
  MAX_CACHE_PATH_BYTES,
  validateCachePathRule,
} from '../../components/helpers';

interface CachePurgeCardProps {
  route: ProxyRouteItem;
}

export function CachePurgeCard({ route }: CachePurgeCardProps) {
  const t = useTranslations('proxyRoutes');
  const [mode, setMode] = useState<CachePurgeMode>('prefix');
  const [selectedHost, setSelectedHost] = useState('all');
  const [customHost, setCustomHost] = useState('');
  const effectiveSelectedHost =
    selectedHost === 'all' ||
    route.zone_domains.some(({ domain }) => domain === selectedHost)
      ? selectedHost
      : 'all';
  const wildcard = effectiveSelectedHost.startsWith('*.');
  const host =
    effectiveSelectedHost === 'all'
      ? ''
      : wildcard
        ? customHost.trim().replace(/\.$/, '').toLowerCase()
        : effectiveSelectedHost;
  const [target, setTarget] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [purging, setPurging] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);

  const validateTarget = (raw: string): string | null => {
    const trimmed = raw.trim();
    if (!trimmed) {
      return t('cachePurgeTargetRequired');
    }
    if (mode === 'url') {
      const pathPart = trimmed.split('?')[0] ?? trimmed;
      if (isCachePathTooLong(trimmed)) {
        return t('validation.cachePathTooLong', { max: MAX_CACHE_PATH_BYTES });
      }
      if (
        !trimmed.startsWith('/') ||
        trimmed.includes('://') ||
        trimmed.includes('#') ||
        /\s/.test(trimmed)
      ) {
        return t('validation.invalidCachePath', { rule: trimmed });
      }
      if (hasCachePathTraversal(pathPart)) {
        return t('validation.invalidCachePathTraversal', { rule: trimmed });
      }
      return null;
    }
    return validateCachePathRule(trimmed, t);
  };

  const executePurge = async (
    purgeMode: CachePurgeMode,
    rawTarget?: string,
  ) => {
    setPurging(true);
    try {
      await ProxyRouteService.purgeCache(route.id, {
        mode: purgeMode,
        ...(host && { host }),
        target: purgeMode === 'site' ? undefined : rawTarget?.trim(),
      });
      toast.success(t('cachePurgeSubmitted'));
      if (purgeMode !== 'site') {
        setTarget('');
      }
      setError(null);
      setConfirmOpen(false);
    } catch (err) {
      toast.error(getErrorMessage(err));
    } finally {
      setPurging(false);
    }
  };

  const handleSubmit = () => {
    if (
      wildcard &&
      (!host.includes('.') ||
        !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(
          host.split('.')[0] ?? '',
        ) ||
        host.slice(host.indexOf('.')) !== effectiveSelectedHost.slice(1))
    ) {
      setError(t('cachePurgeHostInvalid', { domain: effectiveSelectedHost }));
      return;
    }
    if (mode === 'site') {
      setError(null);
      setConfirmOpen(true);
      return;
    }
    const validationError = validateTarget(target);
    if (validationError) {
      setError(validationError);
      return;
    }
    setError(null);
    void executePurge(mode, target);
  };

  return (
    <SectionCard title={t('cachePurgeTitle')} description={t('cachePurgeDesc')}>
      <div className='flex flex-col gap-4'>
        <div className='flex flex-wrap items-end gap-3'>
          <div className='min-w-0 space-y-1.5'>
            <Label htmlFor='cache-purge-host'>{t('cachePurgeHost')}</Label>
            <Select
              value={effectiveSelectedHost}
              disabled={purging}
              onValueChange={(value) => {
                setSelectedHost(value);
                setCustomHost('');
                setError(null);
              }}
            >
              <SelectTrigger
                id='cache-purge-host'
                data-testid='cache-purge-host'
                className='w-full min-w-48'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('cachePurgeAllHosts')}</SelectItem>
                {route.zone_domains.map(({ domain }) => (
                  <SelectItem key={domain} value={domain}>
                    {domain}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          {wildcard && (
            <div className='min-w-0 flex-1 space-y-1.5'>
              <Label htmlFor='cache-purge-subdomain'>
                {t('cachePurgeSubdomain')}
              </Label>
              <Input
                id='cache-purge-subdomain'
                data-testid='cache-purge-subdomain'
                value={customHost}
                placeholder={effectiveSelectedHost.replace('*', 'cdn')}
                disabled={purging}
                onChange={(event) => {
                  setCustomHost(event.target.value);
                  setError(null);
                }}
              />
            </div>
          )}
        </div>
        <div className='grid gap-3 sm:grid-cols-[12rem_minmax(0,1fr)_auto] sm:items-end'>
          <div className='space-y-1.5'>
            <Label htmlFor='cache-purge-mode'>{t('cachePurgeMode')}</Label>
            <Select
              value={mode}
              disabled={purging}
              onValueChange={(value) => {
                setMode(value as CachePurgeMode);
                setError(null);
              }}
            >
              <SelectTrigger
                id='cache-purge-mode'
                data-testid='cache-purge-mode'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='prefix'>
                  {t('cachePurgeModePrefix')}
                </SelectItem>
                <SelectItem value='url'>{t('cachePurgeModeUrl')}</SelectItem>
                <SelectItem value='site'>{t('cachePurgeModeSite')}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          {mode !== 'site' ? (
            <div className='space-y-1.5'>
              <Label htmlFor='cache-purge-target'>
                {t('cachePurgeTarget')}
              </Label>
              <Input
                id='cache-purge-target'
                data-testid='cache-purge-target'
                value={target}
                disabled={purging}
                className='font-mono text-xs'
                placeholder={
                  mode === 'url'
                    ? t('cachePurgeUrlPlaceholder')
                    : t('cachePurgePrefixPlaceholder')
                }
                onChange={(event) => {
                  setTarget(event.target.value);
                  if (error) {
                    setError(null);
                  }
                }}
              />
            </div>
          ) : (
            <p className='text-xs text-muted-foreground sm:pb-2.5'>
              {t('cachePurgeSiteHint')}
            </p>
          )}

          <Button
            type='button'
            variant={mode === 'site' ? 'destructive' : 'dashed'}
            disabled={purging}
            data-testid='cache-purge-submit'
            onClick={handleSubmit}
          >
            {purging ? (
              <Spinner aria-hidden='true' data-icon='inline-start' />
            ) : (
              <Trash2 className='size-4' aria-hidden='true' />
            )}
            {t('cachePurgeAction')}
          </Button>
        </div>

        {error ? (
          <p
            data-testid='cache-purge-error'
            className='text-xs font-medium text-destructive'
          >
            {error}
          </p>
        ) : null}
      </div>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t('cachePurgeConfirmTitle')}
        description={t('cachePurgeConfirmDesc', {
          site: host || route.site_name,
        })}
        confirmLabel={t('cachePurgeAction')}
        tone='destructive'
        loading={purging}
        onConfirm={() => executePurge('site')}
      />
    </SectionCard>
  );
}
