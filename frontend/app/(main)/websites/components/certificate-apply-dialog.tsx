'use client';

import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ChevronDown, Loader2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useId, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';

import { ErrorInline } from '@/components/common';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { FieldError } from '@/components/ui/field';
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
import { Textarea } from '@/components/ui/textarea';
import {
  DnsAccountService,
  dnsAccountsQueryKey,
  type TlsCertificateItem,
  TlsCertificateService,
} from '@/lib/services/openflare';
import { getErrorMessage } from '@/lib/utils';

import { CertificateDomainPicker } from './certificate-domain-picker';
import {
  type AcmeApplyFormValues,
  createAcmeApplySchema,
  defaultAcmeApplyValues,
} from './schemas';

const certificatesQueryKey = ['openflare', 'tls-certificates'];

type CertificateApplyMode = 'create' | 'edit-acme' | 'convert-upload';

interface CertificateApplyDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onApplied?: (certificate: TlsCertificateItem) => void;
  mode?: CertificateApplyMode;
  certificate?: TlsCertificateItem | null;
}

export function CertificateApplyDialog({
  open,
  onOpenChange,
  onApplied,
  mode = 'create',
  certificate,
}: CertificateApplyDialogProps) {
  const t = useTranslations('certificates');
  const common = useTranslations('common');
  const queryClient = useQueryClient();
  const id = useId();
  const returnFocus = useRef<HTMLElement | null>(null);
  const [manual, setManual] = useState(false);
  const [domain, setDomain] = useState('');
  const [showAdvanced, setShowAdvanced] = useState(false);
  const isCreate = mode === 'create';
  const automatic = isCreate && !manual;
  const wildcard = domain ? `*.${domain}` : '';

  const dnsAccountsQuery = useQuery({
    queryKey: dnsAccountsQueryKey,
    queryFn: () => DnsAccountService.list(),
    enabled: open,
  });

  const defaultAcmeAccountQuery = useQuery({
    queryKey: ['openflare', 'acme-accounts', 'default'],
    queryFn: () => TlsCertificateService.getDefaultAcmeAccount(),
    enabled: open,
  });

  const resolve = zodResolver(createAcmeApplySchema(t));
  const form = useForm<AcmeApplyFormValues>({
    defaultValues: defaultAcmeApplyValues,
    resolver(values, context, options) {
      const primaryDomain = automatic ? domain : values.primary_domain;
      return resolve(
        {
          ...values,
          name: isCreate ? primaryDomain : values.name,
          primary_domain: primaryDomain,
          other_domains: automatic ? wildcard : values.other_domains,
        },
        context,
        options,
      );
    },
  });
  const dnsAccountId = form.watch('dns_account_id');
  const domainsQuery = useQuery({
    queryKey: [...dnsAccountsQueryKey, 'domains', dnsAccountId],
    queryFn: ({ signal }) =>
      DnsAccountService.listDomains(dnsAccountId, signal),
    enabled: open && automatic && dnsAccountId > 0,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const domains = domainsQuery.data ?? [];
  const domainsReady =
    domainsQuery.isSuccess && domainsQuery.fetchStatus === 'idle';
  const { errors } = form.formState;
  const primaryDomainError =
    errors.primary_domain ?? (isCreate ? errors.name : undefined);

  const applyMutation = useMutation({
    mutationFn: (values: AcmeApplyFormValues) => {
      if (mode === 'edit-acme' && certificate) {
        return TlsCertificateService.updateAcme(certificate.id, values);
      }
      if (mode === 'convert-upload' && certificate) {
        return TlsCertificateService.convertToAcme(certificate.id, values);
      }
      return TlsCertificateService.apply(values);
    },
    onSuccess: async (result) => {
      await queryClient.invalidateQueries({ queryKey: certificatesQueryKey });
      onApplied?.(result);
      onOpenChange(false);
    },
  });
  const { reset: resetMutation } = applyMutation;

  useEffect(() => {
    if (!open) return;
    resetMutation();
    setManual(false);
    setDomain('');
    const editing = mode === 'edit-acme' && certificate;
    setShowAdvanced(
      Boolean(
        editing &&
          (certificate.dns1 ||
            certificate.dns2 ||
            certificate.disable_cname ||
            certificate.skip_dns),
      ),
    );
    form.reset(
      certificate
        ? {
            ...defaultAcmeApplyValues,
            name: certificate.name,
            remark: certificate.remark || '',
            key_algorithm: certificate.key_algorithm || 'EC256',
            ...(editing && {
              primary_domain: certificate.primary_domain || '',
              other_domains: certificate.other_domains || '',
              acme_account_id: certificate.acme_account_id,
              dns_account_id: certificate.dns_account_id,
              auto_renew: certificate.auto_renew,
              dns1: certificate.dns1 || '',
              dns2: certificate.dns2 || '',
              disable_cname: certificate.disable_cname,
              skip_dns: certificate.skip_dns,
            }),
          }
        : defaultAcmeApplyValues,
    );
  }, [certificate, form, mode, open, resetMutation]);

  useEffect(() => {
    if (
      open &&
      defaultAcmeAccountQuery.data &&
      !form.getValues('acme_account_id')
    ) {
      form.setValue('acme_account_id', defaultAcmeAccountQuery.data.id);
    }
  }, [defaultAcmeAccountQuery.data, form, open]);

  const pending = applyMutation.isPending;
  const selectedDomain = domainsReady && domains.includes(domain) ? domain : '';
  const cannotApply = automatic && !selectedDomain;
  const titleKey =
    mode === 'edit-acme'
      ? 'applyEditTitle'
      : mode === 'convert-upload'
        ? 'applyConvertTitle'
        : 'applyTitle';
  const descriptionKey =
    mode === 'edit-acme'
      ? 'applyEditDesc'
      : mode === 'convert-upload'
        ? 'applyConvertDesc'
        : 'applyDesc';

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!pending) onOpenChange(next);
      }}
    >
      <DialogContent
        className='grid-rows-[auto_minmax(0,1fr)] gap-0 overflow-hidden p-0 sm:max-w-xl'
        showCloseButton={!pending}
        onOpenAutoFocus={() => {
          returnFocus.current =
            document.activeElement instanceof HTMLElement
              ? document.activeElement
              : null;
        }}
        onCloseAutoFocus={(event) => {
          if (returnFocus.current?.isConnected) {
            event.preventDefault();
            returnFocus.current.focus();
          }
        }}
      >
        <DialogHeader className='px-5 pt-5 pb-4 sm:px-6'>
          <DialogTitle>{t(titleKey)}</DialogTitle>
          <DialogDescription className='pr-4'>
            {t(descriptionKey)}
          </DialogDescription>
        </DialogHeader>

        <form
          className='grid min-h-0 grid-rows-[minmax(0,1fr)_auto]'
          onSubmit={form.handleSubmit((values) => {
            if (!cannotApply && !pending) applyMutation.mutate(values);
          })}
        >
          <fieldset
            disabled={pending}
            className='min-w-0 space-y-4 overflow-y-auto px-5 pt-1 pb-4 sm:px-6'
          >
            <div className='space-y-2'>
              <Label htmlFor={`${id}-account`}>{t('dnsAccount')}</Label>
              <Select
                value={String(dnsAccountId)}
                disabled={!dnsAccountsQuery.data?.length}
                onValueChange={(value) => {
                  if (!value) return;
                  setDomain('');
                  form.setValue('dns_account_id', Number(value));
                  form.clearErrors('dns_account_id');
                }}
              >
                <SelectTrigger
                  id={`${id}-account`}
                  className='w-full'
                  aria-invalid={!!errors.dns_account_id}
                  aria-describedby={
                    errors.dns_account_id ? `${id}-account-error` : undefined
                  }
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='0'>{t('selectDnsAccount')}</SelectItem>
                  {dnsAccountsQuery.data?.map((account) => (
                    <SelectItem key={account.id} value={String(account.id)}>
                      {account.name} ({account.type})
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {dnsAccountsQuery.isPending ? (
                <p role='status' className='text-xs text-muted-foreground'>
                  {common('loading')}
                </p>
              ) : dnsAccountsQuery.isError ? (
                <ErrorInline
                  message={t('dnsAccountsFailed')}
                  onRetry={() => void dnsAccountsQuery.refetch()}
                />
              ) : !dnsAccountsQuery.data.length ? (
                <p className='text-xs text-muted-foreground'>
                  {t('noDnsAccounts')}
                </p>
              ) : null}
              <FieldError
                id={`${id}-account-error`}
                errors={[errors.dns_account_id]}
              />
            </div>

            {isCreate && (
              <div className='flex flex-wrap items-center justify-between gap-x-2'>
                {automatic ? (
                  <Label id={`${id}-domain-label`} htmlFor={`${id}-domain`}>
                    {t('dnsDomain')}
                  </Label>
                ) : (
                  <Label htmlFor={`${id}-primary`}>{t('primaryDomain')}</Label>
                )}
                <Button
                  type='button'
                  variant='link'
                  size='sm'
                  className='h-auto p-0'
                  onClick={() => {
                    setManual(!manual);
                    form.clearErrors(['name', 'primary_domain']);
                  }}
                >
                  {automatic
                    ? t('enterDomainsManually')
                    : t('selectFromDnsAccount')}
                </Button>
              </div>
            )}

            {automatic ? (
              <div className='-mt-2 space-y-2'>
                <CertificateDomainPicker
                  id={`${id}-domain`}
                  domain={selectedDomain}
                  domains={domains}
                  disabled={!domainsReady || !domains.length || pending}
                  onSelect={setDomain}
                />
                {dnsAccountId === 0 ? (
                  <p className='text-xs text-muted-foreground'>
                    {t('chooseDnsAccountFirst')}
                  </p>
                ) : domainsQuery.fetchStatus === 'paused' ? (
                  <p role='status' className='text-xs text-muted-foreground'>
                    {t('dnsDomainsPaused')}
                  </p>
                ) : domainsQuery.isFetching ? (
                  <p role='status' className='text-xs text-muted-foreground'>
                    {t('loadingDnsDomains')}
                  </p>
                ) : domainsQuery.isError ? (
                  <ErrorInline
                    message={t('dnsDomainsFailed')}
                    onRetry={() => void domainsQuery.refetch()}
                  />
                ) : domains.length === 0 ? (
                  <p role='status' className='text-xs text-muted-foreground'>
                    {t('noDnsDomains')}
                  </p>
                ) : selectedDomain ? (
                  <p
                    role='status'
                    className='rounded-md border border-dashed px-3 py-2 text-xs text-muted-foreground [overflow-wrap:anywhere]'
                  >
                    {t.rich('wildcardCoverage', {
                      domain,
                      wildcard,
                      coverage: (text) => (
                        <span className='font-medium text-foreground'>
                          {text}
                        </span>
                      ),
                    })}
                  </p>
                ) : (
                  <p className='text-xs text-muted-foreground'>
                    {t('dnsDomainHint')}
                  </p>
                )}
              </div>
            ) : (
              <>
                <div
                  className={isCreate ? '-mt-2' : 'grid gap-4 sm:grid-cols-2'}
                >
                  {!isCreate && (
                    <div className='space-y-2'>
                      <Label htmlFor={`${id}-name`}>{t('name')}</Label>
                      <Input
                        id={`${id}-name`}
                        aria-invalid={!!errors.name}
                        aria-describedby={
                          errors.name ? `${id}-name-error` : undefined
                        }
                        placeholder={t('namePlaceholder')}
                        {...form.register('name')}
                      />
                      <FieldError
                        id={`${id}-name-error`}
                        errors={[errors.name]}
                      />
                    </div>
                  )}
                  <div className='space-y-2'>
                    {!isCreate && (
                      <Label htmlFor={`${id}-primary`}>
                        {t('primaryDomain')}
                      </Label>
                    )}
                    <Input
                      id={`${id}-primary`}
                      placeholder={t('primaryDomainPlaceholder')}
                      autoCapitalize='none'
                      spellCheck={false}
                      aria-invalid={!!primaryDomainError}
                      aria-describedby={
                        primaryDomainError ? `${id}-primary-error` : undefined
                      }
                      {...form.register('primary_domain')}
                    />
                    <FieldError
                      id={`${id}-primary-error`}
                      errors={[primaryDomainError]}
                    />
                  </div>
                </div>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-other`}>{t('otherDomains')}</Label>
                  <Textarea
                    id={`${id}-other`}
                    rows={2}
                    placeholder='example.net'
                    autoCapitalize='none'
                    spellCheck={false}
                    aria-describedby={`${id}-other-hint`}
                    {...form.register('other_domains')}
                  />
                  <p
                    id={`${id}-other-hint`}
                    className='text-xs text-muted-foreground'
                  >
                    {t('otherDomainsHint')}
                  </p>
                </div>
              </>
            )}

            <div className='flex items-start justify-between gap-3 border-t border-dashed pt-3'>
              <div>
                <Label htmlFor={`${id}-renew`}>{t('autoRenew')}</Label>
                <p
                  id={`${id}-renew-hint`}
                  className='mt-1 text-xs text-muted-foreground'
                >
                  {t('autoRenewDesc')}
                </p>
              </div>
              <Switch
                id={`${id}-renew`}
                aria-describedby={`${id}-renew-hint`}
                checked={form.watch('auto_renew')}
                onCheckedChange={(checked) =>
                  form.setValue('auto_renew', checked)
                }
              />
            </div>

            <div className='border-t border-dashed pt-1'>
              <Button
                type='button'
                variant='ghost'
                className='w-full justify-between px-0'
                aria-expanded={showAdvanced}
                aria-controls={`${id}-advanced`}
                onClick={() => setShowAdvanced(!showAdvanced)}
              >
                {t('advanced')}
                <ChevronDown
                  className={`size-4 transition-transform ${showAdvanced ? 'rotate-180' : ''}`}
                />
              </Button>
              <div
                id={`${id}-advanced`}
                hidden={!showAdvanced}
                className='space-y-4 pt-2'
              >
                <div className='grid gap-4 sm:grid-cols-2'>
                  <div className='space-y-2'>
                    <Label htmlFor={`${id}-key`}>{t('keyAlgorithm')}</Label>
                    <Select
                      value={form.watch('key_algorithm')}
                      onValueChange={(value) =>
                        form.setValue('key_algorithm', value)
                      }
                    >
                      <SelectTrigger id={`${id}-key`} className='w-full'>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value='RSA2048'>RSA 2048</SelectItem>
                        <SelectItem value='RSA4096'>RSA 4096</SelectItem>
                        <SelectItem value='EC256'>ECC 256</SelectItem>
                        <SelectItem value='EC384'>ECC 384</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <div className='space-y-2'>
                    <Label htmlFor={`${id}-remark`}>{t('remark')}</Label>
                    <Input
                      id={`${id}-remark`}
                      placeholder={t('remarkPlaceholder')}
                      aria-invalid={!!errors.remark}
                      aria-describedby={
                        errors.remark ? `${id}-remark-error` : undefined
                      }
                      {...form.register('remark')}
                    />
                    <FieldError
                      id={`${id}-remark-error`}
                      errors={[errors.remark]}
                    />
                  </div>
                </div>
                <div className='grid gap-4 sm:grid-cols-2'>
                  <div className='space-y-2'>
                    <Label htmlFor={`${id}-dns1`}>{t('dnsServer1')}</Label>
                    <Input
                      id={`${id}-dns1`}
                      placeholder={t('dnsServerPlaceholder')}
                      {...form.register('dns1')}
                    />
                  </div>
                  <div className='space-y-2'>
                    <Label htmlFor={`${id}-dns2`}>{t('dnsServer2')}</Label>
                    <Input
                      id={`${id}-dns2`}
                      placeholder={t('dnsServerPlaceholder')}
                      {...form.register('dns2')}
                    />
                  </div>
                </div>
                {(
                  [
                    ['disable_cname', 'skipCname', 'skipCnameDesc'],
                    ['skip_dns', 'skipDns', 'skipDnsDesc'],
                  ] as const
                ).map(([field, label, hint]) => (
                  <div
                    key={field}
                    className='flex items-start justify-between gap-3'
                  >
                    <div>
                      <Label htmlFor={`${id}-${field}`}>{t(label)}</Label>
                      <p
                        id={`${id}-${field}-hint`}
                        className='mt-1 text-xs text-muted-foreground'
                      >
                        {t(hint)}
                      </p>
                    </div>
                    <Switch
                      id={`${id}-${field}`}
                      aria-describedby={`${id}-${field}-hint`}
                      checked={form.watch(field)}
                      onCheckedChange={(checked) =>
                        form.setValue(field, checked)
                      }
                    />
                  </div>
                ))}
              </div>
            </div>
          </fieldset>

          <div className='space-y-2 border-t border-dashed px-5 py-3 sm:px-6'>
            {applyMutation.isError && (
              <ErrorInline
                message={getErrorMessage(
                  applyMutation.error,
                  t('requestFailed'),
                )}
              />
            )}
            <DialogFooter className='flex-wrap'>
              <DialogClose asChild>
                <Button type='button' variant='outline' disabled={pending}>
                  {common('cancel')}
                </Button>
              </DialogClose>
              <Button type='submit' disabled={pending || cannotApply}>
                {pending ? (
                  <>
                    <Loader2
                      aria-hidden='true'
                      className='size-3.5 animate-spin'
                    />
                    {t('submitting')}
                  </>
                ) : mode === 'edit-acme' ? (
                  t('saveAndApply')
                ) : mode === 'convert-upload' ? (
                  t('startConvert')
                ) : automatic ? (
                  t('startWildcardApply')
                ) : (
                  t('startApply')
                )}
              </Button>
            </DialogFooter>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
