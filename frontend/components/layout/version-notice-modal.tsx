'use client';

import Link from 'next/link';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CheckCircle2, FileText, History } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { ErrorInline, StatusBadge } from '@/components/common';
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
import { useUser } from '@/contexts/user-context';
import { usePublicConfig } from '@/hooks/use-public-config';
import type { AppLocale } from '@/i18n/config';
import services from '@/lib/services';
import { cn, formatDateTime, getErrorMessage } from '@/lib/utils';

function formatDisplayVersion(version: string): string {
  const trimmed = version.trim();
  if (!trimmed) return '-';
  return trimmed.startsWith('v') ? trimmed.slice(1) : trimmed;
}

export function VersionNoticeModal() {
  const t = useTranslations('layout.versionNotice');
  const locale = useLocale() as AppLocale;
  const queryClient = useQueryClient();
  const { user, loading: userLoading } = useUser();
  const { config: publicConfig, loading: publicConfigLoading } =
    usePublicConfig();
  const isDemoMode = publicConfig?.demo_mode === 'true';
  const queryEnabled =
    !userLoading && !publicConfigLoading && Boolean(user) && !isDemoMode;

  const [dismissedSignature, setDismissedSignature] = useState<string | null>(
    null,
  );
  const [consentState, setConsentState] = useState<{
    signature: string;
    checked: boolean;
  }>({
    signature: '',
    checked: false,
  });

  const pendingQuery = useQuery({
    queryKey: ['user', 'version-notices', 'pending', user?.id ?? ''],
    queryFn: () => services.user.getPendingVersionNotices(),
    enabled: queryEnabled,
    staleTime: 5 * 60 * 1000,
    refetchOnWindowFocus: false,
  });

  const notices = pendingQuery.data?.notices ?? [];
  const versionsSignature = notices.map((item) => item.version).join(',');
  const requiresConsent = notices.some((item) => item.require_consent);
  const isConsentChecked =
    consentState.signature === versionsSignature && consentState.checked;

  const confirmMutation = useMutation({
    mutationFn: () =>
      services.user.confirmVersionNotices({
        versions: notices.map((item) => item.version),
        accepted: requiresConsent ? isConsentChecked : true,
      }),
    onSuccess: async () => {
      toast.success(t('confirmSuccess'));
      setDismissedSignature(versionsSignature);
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: ['user', 'version-notices', 'pending'],
        }),
        queryClient.invalidateQueries({
          queryKey: ['admin', 'update', 'history'],
        }),
      ]);
    },
    onError: (error: unknown) => {
      toast.error(
        t('confirmFailed', {
          error: getErrorMessage(error, t('confirmFailed', { error: '' })),
        }),
      );
    },
  });

  const open =
    queryEnabled &&
    notices.length > 0 &&
    (requiresConsent || dismissedSignature !== versionsSignature);

  if (!open) {
    return null;
  }

  const currentVersion = formatDisplayVersion(
    pendingQuery.data?.current_version ||
      notices[notices.length - 1]?.version ||
      '',
  );
  const fromVersion = pendingQuery.data?.from_version
    ? formatDisplayVersion(pendingQuery.data.from_version)
    : '';

  const title = requiresConsent
    ? t('consentTitle')
    : t('upgradeTitle', { current: currentVersion });
  const description = requiresConsent
    ? t('consentDesc')
    : fromVersion
      ? t('upgradeFromToDesc', { from: fromVersion, current: currentVersion })
      : t('upgradeSingleDesc', { current: currentVersion });

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !requiresConsent && !confirmMutation.isPending) {
          setDismissedSignature(versionsSignature);
        }
      }}
    >
      <DialogContent
        showCloseButton={!requiresConsent}
        className='sm:max-w-xl'
        onEscapeKeyDown={(event) => {
          if (requiresConsent || confirmMutation.isPending) {
            event.preventDefault();
          }
        }}
        onPointerDownOutside={(event) => {
          if (requiresConsent || confirmMutation.isPending) {
            event.preventDefault();
          }
        }}
      >
        <DialogHeader className='gap-2.5'>
          <div className='flex flex-wrap items-center gap-2 pr-6'>
            {requiresConsent ? (
              <FileText
                className='size-5 shrink-0 text-info'
                aria-hidden='true'
              />
            ) : (
              <CheckCircle2
                className='size-5 shrink-0 text-success'
                aria-hidden='true'
              />
            )}
            <DialogTitle className='text-base font-semibold'>
              {title}
            </DialogTitle>
            {requiresConsent ? (
              <StatusBadge tone='info'>{t('consentRequiredBadge')}</StatusBadge>
            ) : notices.length > 1 ? (
              <StatusBadge tone='success'>
                {t('versionsAppliedBadge', { count: notices.length })}
              </StatusBadge>
            ) : null}
          </div>
          <DialogDescription className='text-xs leading-relaxed'>
            {description}
          </DialogDescription>
        </DialogHeader>

        <div className='max-h-[50vh] space-y-3 overflow-y-auto pr-1'>
          {notices.map((notice) => {
            const displayVer = formatDisplayVersion(notice.version);
            const isConsent = notice.notice_kind === 'consent';
            return (
              <div
                key={notice.version}
                className='rounded-lg border border-dashed bg-muted/20 p-3.5'
              >
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div className='flex min-w-0 flex-wrap items-center gap-2'>
                    <span className='font-mono text-xs font-semibold tabular-nums text-foreground'>
                      v{displayVer}
                    </span>
                    {notice.title ? (
                      <span className='truncate text-xs font-medium text-foreground'>
                        {notice.title}
                      </span>
                    ) : null}
                  </div>
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <StatusBadge tone={isConsent ? 'info' : 'success'}>
                      {isConsent ? t('kindConsent') : t('kindUpgrade')}
                    </StatusBadge>
                    <StatusBadge tone='neutral'>
                      {notice.notice_scope === 'all_users'
                        ? t('scopeAllUsers')
                        : t('scopeAdmin')}
                    </StatusBadge>
                  </div>
                </div>

                <p className='mt-2 whitespace-pre-wrap break-words text-xs leading-relaxed text-muted-foreground'>
                  {notice.summary.trim() || t('defaultSummary')}
                </p>

                {notice.applied_at ? (
                  <p className='mt-2 font-mono text-[11px] tabular-nums text-muted-foreground'>
                    {t('appliedAt', {
                      date: formatDateTime(notice.applied_at, locale),
                    })}
                  </p>
                ) : null}
              </div>
            );
          })}
        </div>

        {requiresConsent ? (
          <label
            htmlFor='version-notice-consent-checkbox'
            className='flex cursor-pointer items-start gap-2.5 rounded-lg border border-dashed bg-muted/20 p-3 text-xs leading-relaxed text-foreground'
          >
            <Checkbox
              id='version-notice-consent-checkbox'
              checked={isConsentChecked}
              disabled={confirmMutation.isPending}
              onCheckedChange={(checked) =>
                setConsentState({
                  signature: versionsSignature,
                  checked: checked === true,
                })
              }
              className='mt-0.5'
            />
            <span>{t('consentCheckbox')}</span>
          </label>
        ) : null}

        {confirmMutation.isError ? (
          <ErrorInline
            message={t('confirmFailed', {
              error: getErrorMessage(confirmMutation.error),
            })}
          />
        ) : null}

        <DialogFooter
          className={cn(
            'pt-2',
            user?.is_admin && !requiresConsent
              ? 'flex-col-reverse gap-2 sm:flex-row sm:items-center sm:justify-between'
              : 'flex-col-reverse gap-2 sm:flex-row sm:justify-end',
          )}
        >
          {user?.is_admin && !requiresConsent ? (
            <Button asChild variant='ghost' size='sm' className='px-2'>
              <Link
                href='/admin/settings?tab=info'
                onClick={() => setDismissedSignature(versionsSignature)}
              >
                <History className='size-3.5' aria-hidden='true' />
                {t('viewHistory')}
              </Link>
            </Button>
          ) : null}
          <div className='flex flex-wrap items-center justify-end gap-2'>
            {!requiresConsent ? (
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={confirmMutation.isPending}
                onClick={() => setDismissedSignature(versionsSignature)}
              >
                {t('remindLater')}
              </Button>
            ) : null}
            <Button
              type='button'
              size='sm'
              disabled={
                confirmMutation.isPending ||
                (requiresConsent && !isConsentChecked)
              }
              onClick={() => confirmMutation.mutate()}
            >
              {confirmMutation.isPending ? (
                <Spinner aria-hidden='true' data-icon='inline-start' />
              ) : null}
              {requiresConsent ? t('acceptConsent') : t('confirmUpgrade')}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
