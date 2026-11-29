'use client';

import * as React from 'react';
import { Check, Loader2, Monitor, Moon, Sun } from 'lucide-react';
import { useTheme } from 'next-themes';
import { toast } from 'sonner';
import { useTranslations } from 'next-intl';

import { LanguageSwitcher, PageContainer } from '@/components/common';
import { Button } from '@/components/ui/button';
import { useCustomTheme } from '@/lib/theme';
import { cn } from '@/lib/utils';
import { SettingsSubpageHeader } from '../components/settings-subpage-header';

function ThemeModeSection() {
  const { theme, setTheme } = useTheme();
  const t = useTranslations('settings.appearance');
  const [mounted, setMounted] = React.useState(false);

  React.useEffect(() => {
    setMounted(true);
  }, []);

  const modes = [
    { id: 'light', name: t('modeLight'), icon: Sun },
    { id: 'dark', name: t('modeDark'), icon: Moon },
    { id: 'system', name: t('modeSystem'), icon: Monitor },
  ];

  return (
    <div className='space-y-6'>
      <div>
        <h2 className='text-sm font-medium text-foreground'>
          {t('themeMode')}
        </h2>
        <p className='text-xs text-muted-foreground'>{t('themeModeDesc')}</p>
      </div>

      <div className='flex gap-2'>
        {modes.map((mode) => {
          const Icon = mode.icon;
          const isActive = mounted && theme === mode.id;

          return (
            <Button
              key={mode.id}
              type='button'
              variant={isActive ? 'default' : 'secondary'}
              size='sm'
              onClick={mounted ? () => setTheme(mode.id) : undefined}
              className='flex-1 text-xs'
            >
              <Icon className='mr-1 size-3' />
              {mode.name}
            </Button>
          );
        })}
      </div>
    </div>
  );
}

function InterfaceAppearanceSection() {
  const {
    themes,
    currentThemeId,
    setTheme: setCustomTheme,
    isLoading,
  } = useCustomTheme();
  const { theme: mode } = useTheme();
  const t = useTranslations('settings.appearance');
  const [mounted, setMounted] = React.useState(false);
  const [switching, setSwitching] = React.useState<string | null>(null);

  React.useEffect(() => {
    setMounted(true);
  }, []);

  const handleSetTheme = (themeId: string) => {
    if (switching === themeId) return;
    setSwitching(themeId);
    try {
      setCustomTheme(themeId);
      const themeName =
        themes.find((item) => item.id === themeId)?.name || themeId;
      toast.success(t('switched', { name: themeName }));
    } catch {
      toast.error(t('switchFailed'));
    } finally {
      setSwitching(null);
    }
  };

  const isDark =
    mounted &&
    (mode === 'dark' ||
      (mode === 'system' &&
        typeof window !== 'undefined' &&
        window.matchMedia?.('(prefers-color-scheme: dark)').matches));

  return (
    <div className='space-y-6'>
      <div>
        <h2 className='text-sm font-medium text-foreground'>
          {t('interface')}
        </h2>
        <p className='text-xs text-muted-foreground'>{t('interfaceDesc')}</p>
      </div>

      <div>
        {isLoading ? (
          <div className='flex items-center justify-center p-12'>
            <Loader2 className='size-8 animate-spin text-muted-foreground/50' />
          </div>
        ) : (
          <div className='xs:grid-cols-3 grid grid-cols-2 gap-6 sm:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6'>
            {themes.map((theme) => {
              const isActive =
                currentThemeId === theme.id ||
                (!currentThemeId && theme.id === 'default.css');
              const isSwitching = switching === theme.id;
              const colors = isDark ? theme.colors.dark : theme.colors.light;

              return (
                <button
                  key={theme.id}
                  type='button'
                  onClick={() => handleSetTheme(theme.id)}
                  className={cn(
                    'group relative cursor-pointer overflow-hidden rounded-xl border border-dashed text-left transition-colors',
                    isActive
                      ? 'border-primary ring-2 ring-primary/20'
                      : 'border-border hover:border-primary/50',
                  )}
                >
                  <div
                    className='relative aspect-[4/3] w-full'
                    style={{
                      backgroundColor: colors.background,
                    }}
                  >
                    <div className='flex h-full gap-2 p-2'>
                      <div
                        className='h-full w-1/4 rounded-sm opacity-80'
                        style={{
                          backgroundColor: colors.sidebar,
                        }}
                      />
                      <div className='flex-1 space-y-1.5 pt-1'>
                        <div
                          className='h-1.5 w-1/3 rounded-full opacity-90'
                          style={{
                            backgroundColor: colors.primary,
                          }}
                        />
                        <div
                          className='h-8 w-full rounded-sm opacity-40'
                          style={{
                            backgroundColor: colors.sidebar,
                          }}
                        />
                        <div
                          className='h-4 w-1/2 rounded-sm opacity-30'
                          style={{
                            backgroundColor: colors.sidebar,
                          }}
                        />
                      </div>
                    </div>

                    {isActive && !isSwitching && (
                      <div className='absolute top-2 right-2 z-10 rounded-full bg-primary p-0.5 text-primary-foreground'>
                        <Check className='size-3' />
                      </div>
                    )}
                  </div>

                  <div className='border-t border-dashed bg-card p-2'>
                    <div
                      className={cn(
                        'truncate text-center text-[10px] font-medium transition-colors',
                        isActive ? 'text-primary' : 'text-muted-foreground',
                      )}
                    >
                      {theme.name}
                    </div>
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}

export default function AppearancePage() {
  const ta = useTranslations('settings.appearance');

  return (
    <PageContainer className='space-y-6'>
      <SettingsSubpageHeader breadcrumb={ta('breadcrumb')} srOnlyTitle />

      <ThemeModeSection />

      <div className='space-y-6'>
        <div>
          <h2 className='text-sm font-medium text-foreground'>
            {ta('language')}
          </h2>
          <p className='text-xs text-muted-foreground'>{ta('languageDesc')}</p>
        </div>
        <LanguageSwitcher variant='full' />
      </div>

      <InterfaceAppearanceSection />
    </PageContainer>
  );
}
