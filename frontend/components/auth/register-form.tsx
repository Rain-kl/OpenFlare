'use client';

import { useEffect, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { useRouter, useSearchParams } from 'next/navigation';
import { toast } from 'sonner';
import { useTranslations } from 'next-intl';
import Link from 'next/link';

import { useAuth } from '@/components/providers/auth-provider';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field';
import { AuthHeading } from '@/components/auth/auth-shell';
import { CapWidget } from '@/components/auth/cap-widget';
import {
  consumeRedirectTarget,
  isValidEmail,
  parseConfigBool,
  useCapChallenge,
  useCooldown,
} from '@/components/auth/auth-form-utils';
import { usePublicConfig } from '@/hooks/use-public-config';
import { AuthService } from '@/lib/services/auth';
import type { RegisterRequest } from '@/lib/services/auth/types';

export function RegisterForm() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { setUser } = useAuth();
  const t = useTranslations('auth.register');
  const tCommon = useTranslations('common');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [nickname, setNickname] = useState('');
  const [email, setEmail] = useState('');
  const [code, setCode] = useState('');
  const [registerCooldown, setRegisterCooldown] = useCooldown(0);
  const [errorMessage, setErrorMessage] = useState('');

  const { config: publicConfig, loading: publicConfigLoading } =
    usePublicConfig();

  const registrationEnabled =
    parseConfigBool(publicConfig?.registration_enabled, false) &&
    parseConfigBool(publicConfig?.password_register_enabled, false);

  const emailRegisterEnabled = parseConfigBool(
    publicConfig?.email_register_verification_enabled,
    false,
  );

  const capEnabled = parseConfigBool(publicConfig?.cap_login_enabled, false);
  const capAutoSolve = parseConfigBool(publicConfig?.cap_auto_solve, true);

  const [capScope, setCapScope] = useState<'send_email_code' | 'register'>(
    'send_email_code',
  );

  // 监听 emailRegisterEnabled 改变初始 scope
  useEffect(() => {
    setCapScope(emailRegisterEnabled ? 'send_email_code' : 'register');
  }, [emailRegisterEnabled]);

  const {
    capReady,
    capError,
    capResetKey,
    handleCapToken,
    handleCapError,
    consumeCapHeaders,
    resetCap,
  } = useCapChallenge();

  // Redirect to login if registration is closed
  useEffect(() => {
    if (!publicConfigLoading && publicConfig && !registrationEnabled) {
      toast.error(t('closed'));
      router.replace('/login');
    }
  }, [publicConfigLoading, publicConfig, registrationEnabled, router, t]);

  const registerMutation = useMutation({
    mutationFn: (req: RegisterRequest) =>
      AuthService.register(req, consumeCapHeaders(capEnabled)),
    onSuccess: (user) => {
      setUser(user);
      router.replace(consumeRedirectTarget(searchParams.get('callbackUrl')));
      toast.success(t('success'));
    },
    onError: (error: Error) => {
      setErrorMessage(error.message || t('failed'));
      resetCap(capEnabled);
    },
  });

  const sendRegisterCodeMutation = useMutation({
    mutationFn: (targetEmail: string) =>
      AuthService.sendEmailCode(
        targetEmail,
        'register',
        consumeCapHeaders(capEnabled),
      ),
    onSuccess: () => {
      setRegisterCooldown(60);
      toast.success(t('codeSent'));
      if (capEnabled) {
        setCapScope('register');
        resetCap(true);
      }
    },
    onError: (error: Error) => {
      toast.error(error.message || t('sendCodeFailed'));
      resetCap(capEnabled);
    },
  });

  const registerDisabled =
    registerMutation.isPending ||
    (capEnabled &&
      capScope === 'register' &&
      capAutoSolve &&
      !capReady &&
      !capError);

  const sendCodeDisabled =
    registerCooldown > 0 ||
    sendRegisterCodeMutation.isPending ||
    (capEnabled &&
      capScope === 'send_email_code' &&
      capAutoSolve &&
      !capReady &&
      !capError);

  const handleSendRegisterCode = () => {
    const trimmedEmail = email.trim();
    if (!trimmedEmail) {
      toast.error(t('emailRequired'));
      return;
    }
    if (!isValidEmail(trimmedEmail)) {
      toast.error(t('emailInvalid'));
      return;
    }
    if (capEnabled && capScope === 'send_email_code' && !capReady) {
      toast.error(capAutoSolve ? t('capPending') : t('capRequired'));
      return;
    }
    sendRegisterCodeMutation.mutate(trimmedEmail);
  };

  const handleRegister = () => {
    setErrorMessage('');
    if (!username.trim() || !password) {
      toast.error(t('usernamePasswordRequired'));
      return;
    }
    if (password.length < 8) {
      toast.error(t('passwordTooShort'));
      return;
    }
    const trimmedEmail = email.trim();
    if (!trimmedEmail) {
      toast.error(t('emailEmpty'));
      return;
    }
    if (!isValidEmail(trimmedEmail)) {
      toast.error(t('emailInvalid'));
      return;
    }
    if (emailRegisterEnabled && !code.trim()) {
      toast.error(t('codeRequired'));
      return;
    }
    if (capEnabled && capScope === 'register' && !capReady) {
      toast.error(capAutoSolve ? t('capPending') : t('capRequired'));
      return;
    }
    registerMutation.mutate({
      username: username.trim(),
      password,
      nickname: nickname.trim() || undefined,
      email: trimmedEmail,
      code: code.trim() || undefined,
    });
  };

  if (publicConfigLoading) {
    return (
      <div className='flex items-center justify-center py-24'>
        <Spinner />
      </div>
    );
  }

  if (!registrationEnabled) {
    return null;
  }

  return (
    <div className='flex flex-col gap-6 [@media(max-height:700px)]:gap-4'>
      <AuthHeading
        siteName={publicConfig?.site_name}
        title={t('title')}
        description={t('description')}
      />

      <div className='flex flex-col gap-5 [@media(max-height:700px)]:gap-3'>
        <FieldGroup className='gap-4 [@media(min-width:500px)]:grid [@media(min-width:500px)]:grid-cols-2 [@media(max-height:700px)]:gap-3'>
          <Field className='gap-1.5'>
            <FieldLabel htmlFor='username'>
              {t('username')} <span className='text-destructive'>*</span>
            </FieldLabel>
            <Input
              id='username'
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder={t('usernamePlaceholder')}
              autoComplete='username'
              className='h-10 text-sm [@media(max-height:700px)]:h-9'
              onKeyDown={(e) => e.key === 'Enter' && handleRegister()}
            />
          </Field>
          <Field className='gap-1.5'>
            <FieldLabel htmlFor='nickname'>
              {t('nickname')}
              <span className='ml-1 text-xs font-normal text-muted-foreground'>
                {tCommon('optional')}
              </span>
            </FieldLabel>
            <Input
              id='nickname'
              value={nickname}
              onChange={(e) => setNickname(e.target.value)}
              placeholder={t('nicknamePlaceholder')}
              autoComplete='nickname'
              className='h-10 text-sm [@media(max-height:700px)]:h-9'
              onKeyDown={(e) => e.key === 'Enter' && handleRegister()}
            />
          </Field>
          <Field className='gap-1.5'>
            <FieldLabel htmlFor='email'>
              {t('email')} <span className='text-destructive'>*</span>
            </FieldLabel>
            <Input
              id='email'
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder={t('emailPlaceholder')}
              autoComplete='email'
              className='h-10 text-sm [@media(max-height:700px)]:h-9'
              onKeyDown={(e) => e.key === 'Enter' && handleRegister()}
            />
          </Field>
          <Field className='gap-1.5'>
            <FieldLabel htmlFor='password'>
              {t('password')} <span className='text-destructive'>*</span>
            </FieldLabel>
            <Input
              id='password'
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              type='password'
              placeholder={t('passwordPlaceholder')}
              autoComplete='new-password'
              className='h-10 text-sm [@media(max-height:700px)]:h-9'
              onKeyDown={(e) => e.key === 'Enter' && handleRegister()}
            />
          </Field>
          {emailRegisterEnabled && (
            <Field className='gap-1.5 [@media(min-width:500px)]:col-span-2'>
              <FieldLabel htmlFor='code'>
                {t('emailCode')} <span className='text-destructive'>*</span>
              </FieldLabel>
              <div className='flex gap-2'>
                <Input
                  id='code'
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  placeholder={t('emailCodePlaceholder')}
                  maxLength={6}
                  className='h-10 flex-1 text-sm [@media(max-height:700px)]:h-9'
                  onKeyDown={(e) => e.key === 'Enter' && handleRegister()}
                />
                <Button
                  type='button'
                  variant='outline'
                  onClick={handleSendRegisterCode}
                  disabled={sendCodeDisabled}
                  className='h-10 w-[120px] text-xs [@media(max-height:700px)]:h-9'
                >
                  {registerCooldown > 0
                    ? t('resendIn', { seconds: registerCooldown })
                    : t('getCode')}
                </Button>
              </div>
            </Field>
          )}
        </FieldGroup>

        {capEnabled && (
          <CapWidget
            key={capResetKey}
            scope={capScope}
            onToken={handleCapToken}
            onError={handleCapError}
            autoStart={capAutoSolve}
          />
        )}

        {errorMessage ? (
          <div className='rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive'>
            {errorMessage}
          </div>
        ) : null}

        <Button
          type='button'
          className='h-10 w-full [@media(max-height:700px)]:h-9'
          variant='auth'
          onClick={handleRegister}
          disabled={registerDisabled}
        >
          {registerMutation.isPending ? (
            <>
              <Spinner />
              {t('submitting')}
            </>
          ) : (
            t('submit')
          )}
        </Button>
      </div>

      <div className='text-center text-sm text-muted-foreground'>
        {t('hasAccount')}{' '}
        <Link
          href='/login'
          className='font-medium text-foreground underline underline-offset-4'
        >
          {t('backToLogin')}
        </Link>
      </div>
    </div>
  );
}
