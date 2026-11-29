'use client';

import * as React from 'react';
import { useMutation } from '@tanstack/react-query';
import { Camera } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  ImageCrop,
  ImageCropApply,
  ImageCropContent,
  ImageCropReset,
} from '@/components/ui/image-crop';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import services from '@/lib/services';
import type { UpdateProfileRequest, User } from '@/lib/services/auth';
import { AuthService } from '@/lib/services/auth';

interface ProfileEditDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  user: User;
  onSuccess: () => void;
}

export function ProfileEditDialog({
  open,
  onOpenChange,
  user,
  onSuccess,
}: ProfileEditDialogProps) {
  const t = useTranslations('settings.profile');

  const [nickname, setNickname] = React.useState('');
  const [email, setEmail] = React.useState('');
  const [bio, setBio] = React.useState('');
  const [phone, setPhone] = React.useState('');
  const [gender, setGender] = React.useState('secret');
  const [website, setWebsite] = React.useState('');
  const [location, setLocation] = React.useState('');
  const [avatarUrl, setAvatarUrl] = React.useState('');

  const [cropFile, setCropFile] = React.useState<File | null>(null);
  const [isCropDialogOpen, setIsCropDialogOpen] = React.useState(false);
  const fileInputRef = React.useRef<HTMLInputElement>(null);

  React.useEffect(() => {
    setNickname(user.nickname || '');
    setEmail(user.email || '');
    setBio(user.bio || '');
    setPhone(user.phone || '');
    setGender(user.gender || 'secret');
    setWebsite(user.website || '');
    setLocation(user.location || '');
    setAvatarUrl(user.avatar_url || '');
  }, [user, open]);

  const updateProfileMutation = useMutation({
    mutationFn: (req: UpdateProfileRequest) => AuthService.updateProfile(req),
    onSuccess: () => {
      toast.success(t('profileUpdateSuccess'));
      onOpenChange(false);
      onSuccess();
    },
    onError: (error: Error) => {
      toast.error(error.message || t('profileUpdateFailed'));
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    updateProfileMutation.mutate({
      nickname,
      email,
      avatar_url: avatarUrl,
      bio,
      phone,
      gender,
      website,
      location,
    });
  };

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (file) {
      setCropFile(file);
      setIsCropDialogOpen(true);
    }
  };

  const handleCroppedImage = async (croppedBase64: string) => {
    try {
      const res = await services.upload.uploadBase64Image(
        croppedBase64,
        'avatar',
        'avatar.png',
      );
      setAvatarUrl(`/f/${res.id}`);
      setIsCropDialogOpen(false);
      setCropFile(null);
      toast.success(t('avatarUploadSuccess'));
    } catch (err) {
      toast.error((err as Error).message || t('avatarUploadFailed'));
    }
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className='max-w-md'>
          <DialogHeader>
            <DialogTitle>{t('editProfileTitle')}</DialogTitle>
            <DialogDescription>{t('editProfileDesc')}</DialogDescription>
          </DialogHeader>

          <form onSubmit={handleSubmit} className='space-y-4'>
            <div className='flex flex-col items-center gap-2 py-2'>
              <button
                type='button'
                className='group relative cursor-pointer rounded-full border border-dashed transition-colors hover:border-primary/50'
                onClick={() => fileInputRef.current?.click()}
              >
                <Avatar className='size-20 border border-dashed border-primary/10'>
                  <AvatarImage src={avatarUrl} alt={nickname} />
                  <AvatarFallback className='bg-primary text-xl font-bold text-primary-foreground'>
                    {(nickname || 'U').slice(0, 2).toUpperCase()}
                  </AvatarFallback>
                </Avatar>
                <div className='absolute inset-0 flex items-center justify-center rounded-full bg-black/40 opacity-0 transition-opacity group-hover:opacity-100'>
                  <Camera className='size-5 text-white' />
                </div>
              </button>
              <span className='text-[10px] text-muted-foreground'>
                {t('uploadAvatar')}
              </span>
              <input
                type='file'
                ref={fileInputRef}
                accept='image/*'
                className='hidden'
                onChange={handleFileChange}
              />
            </div>

            <div className='grid grid-cols-2 gap-3'>
              <div className='space-y-1'>
                <Label htmlFor='nickname' className='text-xs'>
                  {t('nickname')}
                </Label>
                <Input
                  id='nickname'
                  value={nickname}
                  onChange={(e) => setNickname(e.target.value)}
                  className='h-8 rounded-lg text-xs'
                  placeholder={t('nicknamePlaceholder')}
                  required
                />
              </div>

              <div className='space-y-1'>
                <Label htmlFor='email' className='text-xs'>
                  {t('email')}
                </Label>
                <Input
                  id='email'
                  type='email'
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  className='h-8 rounded-lg text-xs'
                  placeholder={t('emailPlaceholder')}
                />
              </div>

              <div className='space-y-1'>
                <Label htmlFor='phone' className='text-xs'>
                  {t('phone')}
                </Label>
                <Input
                  id='phone'
                  value={phone}
                  onChange={(e) => setPhone(e.target.value)}
                  className='h-8 rounded-lg text-xs'
                  placeholder={t('phonePlaceholder')}
                />
              </div>

              <div className='space-y-1'>
                <Label htmlFor='gender' className='text-xs'>
                  {t('gender')}
                </Label>
                <Select value={gender} onValueChange={setGender}>
                  <SelectTrigger
                    id='gender'
                    size='sm'
                    className='h-8 w-full text-xs'
                  >
                    <SelectValue placeholder={t('genderPlaceholder')} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value='male'>{t('genderMale')}</SelectItem>
                    <SelectItem value='female'>{t('genderFemale')}</SelectItem>
                    <SelectItem value='secret'>{t('genderSecret')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className='space-y-1'>
                <Label htmlFor='website' className='text-xs'>
                  {t('website')}
                </Label>
                <Input
                  id='website'
                  value={website}
                  onChange={(e) => setWebsite(e.target.value)}
                  className='h-8 rounded-lg text-xs'
                  placeholder='https://...'
                />
              </div>

              <div className='space-y-1'>
                <Label htmlFor='location' className='text-xs'>
                  {t('location')}
                </Label>
                <Input
                  id='location'
                  value={location}
                  onChange={(e) => setLocation(e.target.value)}
                  className='h-8 rounded-lg text-xs'
                  placeholder={t('locationPlaceholder')}
                />
              </div>
            </div>

            <div className='space-y-1'>
              <Label htmlFor='bio' className='text-xs'>
                {t('bio')}
              </Label>
              <Textarea
                id='bio'
                value={bio}
                onChange={(e) => setBio(e.target.value)}
                className='min-h-[60px] rounded-lg text-xs'
                placeholder={t('bioPlaceholder')}
              />
            </div>

            <DialogFooter className='pt-2'>
              <Button
                type='button'
                variant='dashed'
                size='sm'
                className='h-8 text-xs'
                onClick={() => onOpenChange(false)}
              >
                {t('cancel')}
              </Button>
              <Button
                type='submit'
                size='sm'
                className='h-8 text-xs'
                disabled={updateProfileMutation.isPending}
              >
                {updateProfileMutation.isPending
                  ? t('saving')
                  : t('saveChanges')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={isCropDialogOpen} onOpenChange={setIsCropDialogOpen}>
        <DialogContent className='max-w-md'>
          <DialogHeader>
            <DialogTitle>{t('cropAvatar')}</DialogTitle>
            <DialogDescription>{t('cropAvatarDesc')}</DialogDescription>
          </DialogHeader>

          {cropFile ? (
            <div className='flex flex-col items-center gap-4 py-2'>
              <ImageCrop file={cropFile} aspect={1} onCrop={handleCroppedImage}>
                <ImageCropContent className='max-w-sm rounded-lg border border-dashed' />
                <div className='mt-3 flex justify-center gap-2'>
                  <ImageCropReset />
                  <ImageCropApply />
                </div>
              </ImageCrop>
            </div>
          ) : null}

          <DialogFooter>
            <Button
              type='button'
              variant='dashed'
              size='sm'
              className='h-8 text-xs'
              onClick={() => {
                setIsCropDialogOpen(false);
                setCropFile(null);
              }}
            >
              {t('cancel')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
