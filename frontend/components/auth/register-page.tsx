'use client';

import { useEffect } from 'react';
import { RegisterForm } from '@/components/auth/register-form';
import { AuthShell } from '@/components/auth/auth-shell';
import { Spinner } from '@/components/ui/spinner';
import { usePublicConfig } from '@/hooks/use-public-config';

export function RegisterPage() {
  const { config: publicConfig, loading: publicConfigLoading } =
    usePublicConfig();
  const isDemoMode = publicConfig?.demo_mode === 'true';

  useEffect(() => {
    if (isDemoMode) {
      window.location.replace('/');
    }
  }, [isDemoMode]);

  if (publicConfigLoading || isDemoMode) {
    return (
      <AuthShell wide>
        <div className='flex items-center justify-center py-16'>
          <Spinner className='size-8' />
        </div>
      </AuthShell>
    );
  }

  return (
    <AuthShell wide>
      <RegisterForm />
    </AuthShell>
  );
}
