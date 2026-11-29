import type { ReactNode } from 'react';
import type { LucideIcon } from 'lucide-react';

import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';

export interface SectionCardProps {
  title: ReactNode;
  description?: ReactNode;
  icon?: LucideIcon;
  action?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  compactHeader?: boolean;
  className?: string;
  contentClassName?: string;
}

/**
 * Dashed flat section card with unified header, optional icon, action slot, and footer.
 */
export function SectionCard({
  title,
  description,
  icon: Icon,
  action,
  footer,
  children,
  compactHeader = true,
  className,
  contentClassName,
}: SectionCardProps) {
  return (
    <Card className={className}>
      <CardHeader className={compactHeader ? 'pb-3' : undefined}>
        <div className='flex items-center gap-2'>
          {Icon ? (
            <Icon className='size-4 shrink-0 text-primary' aria-hidden='true' />
          ) : null}
          <CardTitle className='text-sm font-semibold'>{title}</CardTitle>
        </div>
        {description ? (
          <CardDescription className='text-xs'>{description}</CardDescription>
        ) : null}
        {action ? <CardAction>{action}</CardAction> : null}
      </CardHeader>
      <CardContent className={contentClassName}>{children}</CardContent>
      {footer ? <CardFooter>{footer}</CardFooter> : null}
    </Card>
  );
}
