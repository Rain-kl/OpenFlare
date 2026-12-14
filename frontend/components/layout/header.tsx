'use client';

import { memo, useEffect, useRef, useState } from 'react';
import Link from 'next/link';
import { AnimatePresence, motion } from 'motion/react';
import { useTranslations } from 'next-intl';
import { Button } from '@/components/ui/button';
import {
  Bell,
  Info,
  Maximize2,
  Minimize2,
  Moon,
  Search,
  Settings,
  Sun,
  X,
} from 'lucide-react';
import { useUser } from '@/contexts/user-context';
import { useBellRing } from '@/contexts/bell-ring-context';
import { useNotificationSettings } from '@/contexts/notification-settings-context';
import { usePublicConfig } from '@/hooks/use-public-config';
import { SidebarTrigger } from '@/components/ui/sidebar';
import { useTheme } from 'next-themes';
import { useRouter } from 'next/navigation';
import { SearchDialog } from '@/components/layout/search-dialog';
import { Kbd } from '@/components/ui/kbd';
import { LanguageSwitcher } from '@/components/common/language-switcher';
import { SensitiveVisibilityToggle } from '@/components/common/sensitive';
import { BrandMark } from '@/components/common/brand/brand-mark';

/**
 * 铃铛按钮组件
 */
const BellButton = memo(function BellButton() {
  const { isRinging } = useBellRing();
  const { showBell, isMounted } = useNotificationSettings();
  const t = useTranslations('layout.header');
  const [isClickAnimating, setIsClickAnimating] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
      }
    };
  }, []);

  if (!isMounted) return null;
  if (!showBell) return null;

  const handleClick = () => {
    setIsClickAnimating(true);
    if (timerRef.current) {
      clearTimeout(timerRef.current);
    }
    timerRef.current = setTimeout(() => setIsClickAnimating(false), 600);
  };

  return (
    <Button
      variant='ghost'
      size='icon'
      className='size-9 text-muted-foreground hover:text-foreground'
      onClick={handleClick}
    >
      <Bell
        className='size-[18px]'
        style={
          isRinging || isClickAnimating
            ? {
                animation: 'var(--animate-bell-ring)',
                transformOrigin: 'top center',
              }
            : undefined
        }
      />
      <span className='sr-only'>{t('notifications')}</span>
    </Button>
  );
});

/**
 * 站点头部组件
 * 用于显示站点头部
 *
 * @example
 * ```tsx
 * <SiteHeader />
 * ```
 */
export function SiteHeader({
  isFullWidth = false,
  onToggleFullWidth,
}: {
  isFullWidth?: boolean;
  onToggleFullWidth?: (value: boolean) => void;
}) {
  const { user } = useUser();
  const { config: publicConfig } = usePublicConfig();
  const isDemoMode = publicConfig?.demo_mode === 'true';
  const { setTheme, resolvedTheme } = useTheme();
  const router = useRouter();
  const t = useTranslations('layout.header');
  const [mounted, setMounted] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);

  const [metaKey, setMetaKey] = useState('⌘');

  useEffect(() => {
    setMounted(true);
    if (
      typeof navigator !== 'undefined' &&
      !navigator.userAgent?.includes('Mac')
    ) {
      setMetaKey('Ctrl');
    }
  }, []);

  return (
    <div className='flex flex-col w-full'>
      <AppBanner />
      {isDemoMode && (
        <div className='flex items-center justify-center gap-2 border-b border-dashed border-info/30 bg-info/10 px-4 py-2 text-xs text-info sm:text-sm'>
          <Info className='size-4 shrink-0 text-info' aria-hidden='true' />
          <span>{t('demoBanner')}</span>
        </div>
      )}
      {!isDemoMode && user?.need_change_password && (
        <div className='flex items-center justify-between gap-4 border-b border-warning/25 bg-warning/10 px-4 py-3 text-xs text-warning sm:text-sm'>
          <div className='flex items-center gap-2'>
            <Info className='size-4 shrink-0 text-warning' aria-hidden='true' />
            <span>{t('changePasswordBanner')}</span>
          </div>
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='shrink-0 border-warning/30 bg-transparent text-warning hover:border-warning/50 hover:text-warning'
            onClick={() => router.push('/settings/profile')}
          >
            {t('changePasswordAction')}
          </Button>
        </div>
      )}
      <header className='flex h-(--header-height) shrink-0 items-center bg-background px-4 md:px-0'>
        <div className='flex w-full items-center justify-between md:hidden'>
          <div className='flex items-center gap-2'>
            <SidebarTrigger />
            <Link href='/' aria-label='OpenFlare' className='flex shrink-0'>
              <BrandMark className='h-5' />
            </Link>
            <span className='text-sm font-medium truncate max-w-[120px]'>
              {user?.nickname || user?.username || t('guest')}
            </span>
          </div>
          <div className='flex items-center gap-1'>
            <Button
              variant='ghost'
              size='icon'
              className='size-9 text-muted-foreground hover:text-foreground'
              onClick={() => setSearchOpen(true)}
            >
              <Search className='size-[18px]' />
              <span className='sr-only'>{t('search')}</span>
            </Button>
            <BellButton />
            <SensitiveVisibilityToggle />
            <LanguageSwitcher />
            <Button
              variant='ghost'
              size='icon'
              className='size-9 text-muted-foreground hover:text-foreground'
              onClick={() => router.push('/settings')}
            >
              <Settings className='size-[18px]' />
              <span className='sr-only'>{t('settings')}</span>
            </Button>
          </div>
        </div>

        <div
          className={`hidden md:flex w-full items-center gap-4 transition-all duration-300 ease-in-out ${!isFullWidth ? 'max-w-[1320px]' : 'max-w-full'} mx-auto md:px-8 lg:px-12`}
        >
          <Button
            type='button'
            variant='ghost'
            className='h-8 w-64 justify-start gap-2 border border-border/60 bg-muted/70 px-3 text-muted-foreground hover:border-border hover:bg-muted'
            onClick={() => setSearchOpen(true)}
          >
            <Search className='size-4' />
            <span>{t('search')}</span>
            <Kbd
              aria-hidden='true'
              className='ml-auto gap-0.5 font-mono text-foreground/70'
            >
              <span>{metaKey}</span>
              <span>K</span>
            </Kbd>
          </Button>

          <div className='ml-auto flex items-center gap-1'>
            <BellButton />
            <SensitiveVisibilityToggle />
            <LanguageSwitcher />
            <Button
              variant='ghost'
              size='icon'
              className='size-9 text-muted-foreground hover:text-foreground'
              onClick={() => router.push('/settings')}
            >
              <Settings className='size-[18px]' />
              <span className='sr-only'>{t('settings')}</span>
            </Button>

            <Button
              variant='ghost'
              size='icon'
              className='size-9 text-muted-foreground hover:text-foreground'
              onClick={() => onToggleFullWidth?.(!isFullWidth)}
            >
              {isFullWidth ? (
                <Minimize2 className='size-[18px]' />
              ) : (
                <Maximize2 className='size-[18px]' />
              )}
              <span className='sr-only'>{t('toggleFullWidth')}</span>
            </Button>

            <Button
              variant='ghost'
              size='icon'
              className='size-9 text-muted-foreground hover:text-foreground'
              onClick={() =>
                setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')
              }
            >
              {mounted ? (
                resolvedTheme === 'dark' ? (
                  <Sun className='size-[18px]' />
                ) : (
                  <Moon className='size-[18px]' />
                )
              ) : (
                <Moon className='size-[18px]' />
              )}
              <span className='sr-only'>{t('toggleTheme')}</span>
            </Button>
          </div>
        </div>

        {mounted && (
          <SearchDialog open={searchOpen} onOpenChange={setSearchOpen} />
        )}
      </header>
    </div>
  );
}

function AppBanner() {
  const t = useTranslations('layout.header');
  const [isVisible, setIsVisible] = useState(false);
  const bannerKey = 'openflare-banner-dismissed';

  useEffect(() => {
    const dismissed = localStorage.getItem(bannerKey);
    if (!dismissed) {
      setIsVisible(true);
    }
  }, []);

  const handleDismiss = () => {
    localStorage.setItem(bannerKey, 'true');
    setIsVisible(false);
  };

  return (
    <AnimatePresence>
      {isVisible && (
        <motion.div
          initial={{ height: 0, opacity: 0 }}
          animate={{ height: 'auto', opacity: 1 }}
          exit={{ height: 0, opacity: 0 }}
          transition={{ duration: 0.3, ease: 'easeInOut' }}
          className='relative flex w-full items-center justify-center bg-muted/50 overflow-hidden'
        >
          <div className='flex w-full items-center justify-center px-4 pr-10 py-2 text-xs md:text-[13px] font-medium text-muted-foreground'>
            <p className='flex flex-wrap items-center justify-center gap-x-2 text-center'>
              <span className='text-foreground'>{t('bannerTitle')}</span>
              <a
                href='https://openflare.cc/changelog/'
                target='_blank'
                rel='noopener noreferrer'
                className='underline underline-offset-4 hover:text-foreground'
              >
                {t('bannerLink')}
              </a>
            </p>
            <Button
              type='button'
              variant='ghost'
              size='icon'
              aria-label={t('dismiss')}
              className='absolute right-2 top-1/2 size-6 -translate-y-1/2 text-muted-foreground hover:text-foreground shrink-0'
              onClick={handleDismiss}
            >
              <X className='size-3.5' aria-hidden='true' />
            </Button>
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
