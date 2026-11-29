import {
  FileArchive,
  FileAudio,
  FileImage,
  FileText,
  FileVideo,
} from 'lucide-react';

import { cn } from '@/lib/utils';

export interface FileMimeIconProps {
  mimeType: string;
  className?: string;
}

/**
 * Renders a semantic Lucide icon matching a file's MIME type.
 */
export function FileMimeIcon({
  mimeType,
  className = 'size-8',
}: FileMimeIconProps) {
  if (mimeType.startsWith('image/')) {
    return <FileImage className={cn(className, 'text-info')} />;
  }
  if (mimeType.startsWith('video/')) {
    return <FileVideo className={cn(className, 'text-primary')} />;
  }
  if (mimeType.startsWith('audio/')) {
    return <FileAudio className={cn(className, 'text-success')} />;
  }
  if (
    mimeType.includes('zip') ||
    mimeType.includes('tar') ||
    mimeType.includes('gzip')
  ) {
    return <FileArchive className={cn(className, 'text-warning')} />;
  }
  return <FileText className={cn(className, 'text-muted-foreground')} />;
}
