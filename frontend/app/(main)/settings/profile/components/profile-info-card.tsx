'use client';

import * as React from 'react';
import { motion, useAnimation } from 'motion/react';
import {
  BookOpen,
  Edit,
  Globe,
  Info,
  Mail,
  MapPin,
  Phone,
  Shield,
  User as UserIcon,
} from 'lucide-react';
import { useTranslations } from 'next-intl';

import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar';
import { Button } from '@/components/ui/button';
import { Separator } from '@/components/ui/separator';
import type { User } from '@/lib/services/auth';

interface ProfileInfoCardProps {
  user: User;
  onEdit: () => void;
}

export function ProfileInfoCard({ user, onEdit }: ProfileInfoCardProps) {
  const t = useTranslations('settings.profile');
  const controls = useAnimation();
  const isAnimatingRef = React.useRef(false);
  const animTimerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);

  React.useEffect(() => {
    return () => {
      if (animTimerRef.current) {
        clearTimeout(animTimerRef.current);
      }
    };
  }, []);

  const handleAvatarClick = () => {
    if (isAnimatingRef.current) return;
    isAnimatingRef.current = true;
    void controls.start({
      rotate: [0, -20, 20, -20, 20, 0],
      transition: { duration: 0.5, ease: 'easeInOut' },
    });
    animTimerRef.current = setTimeout(() => {
      isAnimatingRef.current = false;
    }, 650);
  };

  const getGenderLabel = (g?: string) => {
    switch (g) {
      case 'male':
        return t('genderMale');
      case 'female':
        return t('genderFemale');
      case 'secret':
        return t('genderSecret');
      default:
        return g || t('genderSecret');
    }
  };

  return (
    <div className='space-y-6 rounded-lg border border-dashed bg-card p-6'>
      <div className='flex items-center justify-between border-b border-dashed pb-4'>
        <div>
          <h2 className='text-lg font-semibold tracking-tight'>
            {t('basicInfo')}
          </h2>
          <p className='text-xs text-muted-foreground'>{t('basicInfoDesc')}</p>
        </div>
        <Button variant='dashed' size='sm' className='text-xs' onClick={onEdit}>
          <Edit className='mr-1.5 size-3.5' />
          {t('editProfile')}
        </Button>
      </div>

      <div className='flex flex-col items-center gap-6 pt-2 sm:flex-row sm:items-start'>
        <motion.div
          animate={controls}
          onClick={handleAvatarClick}
          className='shrink-0 origin-center cursor-pointer'
          whileHover={{ scale: 1.05 }}
        >
          <Avatar className='size-20 border-2 border-dashed border-primary/20 md:size-24'>
            <AvatarImage
              src={user.avatar_url}
              alt={user.nickname || user.username}
            />
            <AvatarFallback className='bg-primary text-2xl font-bold text-primary-foreground'>
              {(user.nickname || user.username).slice(0, 2).toUpperCase()}
            </AvatarFallback>
          </Avatar>
        </motion.div>

        <div className='w-full flex-1 space-y-6'>
          <div className='grid grid-cols-1 gap-6 sm:grid-cols-2 md:grid-cols-3'>
            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <UserIcon className='size-3 text-muted-foreground/70' />
                {t('account')}
              </div>
              <div className='text-sm font-semibold'>@{user.username}</div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <UserIcon className='size-3 text-muted-foreground/70' />
                {t('nickname')}
              </div>
              <div className='text-sm font-semibold'>
                {user.nickname || t('notSet')}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <Info className='size-3 text-muted-foreground/70' />
                {t('uid')}
              </div>
              <div className='font-mono text-sm font-semibold'>{user.id}</div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <Mail className='size-3 text-muted-foreground/70' />
                {t('email')}
              </div>
              <div className='max-w-[220px] truncate text-sm font-semibold'>
                {user.email || t('notBound')}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <Phone className='size-3 text-muted-foreground/70' />
                {t('phone')}
              </div>
              <div className='text-sm font-semibold'>
                {user.phone || t('notSet')}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <UserIcon className='size-3 text-muted-foreground/70' />
                {t('gender')}
              </div>
              <div className='text-sm font-semibold'>
                {getGenderLabel(user.gender)}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <Globe className='size-3 text-muted-foreground/70' />
                {t('website')}
              </div>
              <div className='max-w-[220px] truncate text-sm font-semibold'>
                {user.website ? (
                  <a
                    href={
                      user.website.startsWith('http')
                        ? user.website
                        : `http://${user.website}`
                    }
                    target='_blank'
                    rel='noopener noreferrer'
                    className='text-primary hover:underline'
                  >
                    {user.website}
                  </a>
                ) : (
                  t('notSet')
                )}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <MapPin className='size-3 text-muted-foreground/70' />
                {t('location')}
              </div>
              <div className='text-sm font-semibold'>
                {user.location || t('notSet')}
              </div>
            </div>

            <div className='space-y-1'>
              <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
                <Shield className='size-3 text-muted-foreground/70' />
                {t('isAdmin')}
              </div>
              <div className='flex items-center gap-1 text-sm font-semibold'>
                {user.is_admin ? (
                  <span className='flex items-center gap-1 text-destructive'>
                    <Shield className='size-3.5' />
                    {t('yes')}
                  </span>
                ) : (
                  <span>{t('no')}</span>
                )}
              </div>
            </div>
          </div>

          <Separator className='border-dashed' />

          <div className='space-y-1'>
            <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
              <BookOpen className='size-3 text-muted-foreground/70' />
              {t('bio')}
            </div>
            <div className='max-w-2xl rounded-lg border border-dashed bg-muted/20 p-3 text-sm leading-relaxed text-foreground/80'>
              {user.bio || t('bioDefault')}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
