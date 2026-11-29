'use client';

import * as React from 'react';
import { useMutation } from '@tanstack/react-query';
import { Info, Lock } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import type { ChangePasswordRequest } from '@/lib/services/auth';
import { AuthService } from '@/lib/services/auth';

interface PasswordChangeCardProps {
  needChangePassword?: boolean;
  onSuccess: () => void;
}

export function PasswordChangeCard({
  needChangePassword,
  onSuccess,
}: PasswordChangeCardProps) {
  const t = useTranslations('settings.profile');
  const [oldPassword, setOldPassword] = React.useState('');
  const [newPassword, setNewPassword] = React.useState('');
  const [confirmPassword, setConfirmPassword] = React.useState('');

  const changePasswordMutation = useMutation({
    mutationFn: (req: ChangePasswordRequest) => AuthService.changePassword(req),
    onSuccess: () => {
      toast.success(t('passwordChangeSuccess'));
      setOldPassword('');
      setNewPassword('');
      setConfirmPassword('');
      onSuccess();
    },
    onError: (error: Error) => {
      toast.error(error.message || t('passwordChangeFailed'));
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (newPassword !== confirmPassword) {
      toast.error(t('passwordMismatch'));
      return;
    }
    if (newPassword.length < 8) {
      toast.error(t('passwordTooShort'));
      return;
    }
    changePasswordMutation.mutate({
      old_password: oldPassword,
      new_password: newPassword,
    });
  };

  return (
    <div className='flex flex-col justify-between space-y-6 rounded-lg border border-dashed bg-card p-6'>
      <div>
        <div className='flex items-center gap-2 border-b border-dashed pb-4'>
          <div className='rounded-lg bg-warning/10 p-1.5 text-warning'>
            <Lock className='size-4' />
          </div>
          <div>
            <h2 className='text-base font-semibold tracking-tight'>
              {t('changePassword')}
            </h2>
            <p className='text-[11px] text-muted-foreground'>
              {t('changePasswordDesc')}
            </p>
          </div>
        </div>

        {needChangePassword ? (
          <div className='mt-4 flex items-start gap-2.5 rounded-lg border border-dashed border-warning/30 bg-warning/5 px-3.5 py-2.5 text-xs text-warning'>
            <Info className='mt-0.5 size-4 shrink-0' />
            <div>
              <p className='font-semibold'>{t('passwordRiskWarning')}</p>
              <p className='mt-0.5 font-normal leading-relaxed text-warning/80'>
                {t('mustChangePassword')}
              </p>
            </div>
          </div>
        ) : null}

        <form onSubmit={handleSubmit} className='space-y-3 pt-4'>
          <div className='space-y-1.5'>
            <label
              htmlFor='current-password'
              className='text-xs font-medium text-muted-foreground'
            >
              {t('currentPassword')}
            </label>
            <Input
              id='current-password'
              type='password'
              placeholder={t('currentPasswordPlaceholder')}
              value={oldPassword}
              onChange={(e) => setOldPassword(e.target.value)}
              className='h-8 rounded-lg text-xs'
              required
            />
          </div>
          <div className='space-y-1.5'>
            <label
              htmlFor='new-password'
              className='text-xs font-medium text-muted-foreground'
            >
              {t('newPassword')}
            </label>
            <Input
              id='new-password'
              type='password'
              placeholder={t('newPasswordPlaceholder')}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              className='h-8 rounded-lg text-xs'
              required
            />
          </div>
          <div className='space-y-1.5'>
            <label
              htmlFor='confirm-new-password'
              className='text-xs font-medium text-muted-foreground'
            >
              {t('confirmNewPassword')}
            </label>
            <Input
              id='confirm-new-password'
              type='password'
              placeholder={t('confirmNewPasswordPlaceholder')}
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              className='h-8 rounded-lg text-xs'
              required
            />
          </div>

          <div className='pt-2'>
            <Button
              type='submit'
              size='sm'
              className='h-8 w-full text-xs sm:w-auto'
              disabled={changePasswordMutation.isPending}
            >
              {changePasswordMutation.isPending
                ? t('submitting')
                : t('confirmChange')}
            </Button>
          </div>
        </form>
      </div>
    </div>
  );
}
