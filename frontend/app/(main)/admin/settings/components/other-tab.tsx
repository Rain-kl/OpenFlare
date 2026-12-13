'use client';

import { ComponentType, useMemo } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Bell,
  Database,
  FileSearch,
  FileText,
  FolderOpen,
  Home,
  Info,
  Layers,
  LayoutList,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Terminal,
  UserRound,
  LayoutDashboard,
  Route,
  Server,
  Globe,
  Globe2,
  ScrollText,
  Gauge,
} from 'lucide-react';

import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import { Switch } from '@/components/ui/switch';
import { parseMenuDisplayConfig } from '@/lib/navigation/openflare-nav';
import services from '@/lib/services';
import type { SystemConfig } from '@/lib/services/admin';
import { toast } from 'sonner';
import { useTranslations } from 'next-intl';

interface MenuItem {
  path: string;
  labelKey: string;
  descKey: string;
  icon: ComponentType<{ className?: string }>;
  readOnly?: boolean;
}

interface MenuGroup {
  nameKey: string;
  items: MenuItem[];
}

const MENU_GROUPS: MenuGroup[] = [
  {
    nameKey: 'groupBusiness',
    items: [
      {
        path: '/',
        labelKey: 'dashboard',
        descKey: 'descDashboard',
        icon: LayoutDashboard,
        readOnly: true,
      },
      {
        path: '/nodes',
        labelKey: 'nodeList',
        descKey: 'descNodes',
        icon: Server,
      },
      {
        path: '/nodes/ping',
        labelKey: 'nodePing',
        descKey: 'descNodePing',
        icon: Activity,
      },
      {
        path: '/nodes/exec',
        labelKey: 'nodeExec',
        descKey: 'descNodeExec',
        icon: Terminal,
      },
      {
        path: '/proxy-routes',
        labelKey: 'proxyRoutes',
        descKey: 'descProxyRoutes',
        icon: Route,
      },
      {
        path: '/websites',
        labelKey: 'websites',
        descKey: 'descWebsites',
        icon: Globe,
      },
      {
        path: '/certificates',
        labelKey: 'certificates',
        descKey: 'descCertificates',
        icon: ShieldCheck,
      },
      {
        path: '/dns-accounts',
        labelKey: 'dnsAccounts',
        descKey: 'descDnsAccounts',
        icon: Settings,
      },
      {
        path: '/cloudflare',
        labelKey: 'dnsResolve',
        descKey: 'descDnsResolve',
        icon: Globe2,
      },
      {
        path: '/dns/smartdns',
        labelKey: 'smartDns',
        descKey: 'descSmartDns',
        icon: Globe2,
      },
      {
        path: '/origins',
        labelKey: 'origins',
        descKey: 'descOrigins',
        icon: Home,
      },
      {
        path: '/waf',
        labelKey: 'waf',
        descKey: 'descWaf',
        icon: ShieldCheck,
      },
      {
        path: '/ip-groups',
        labelKey: 'ipGroups',
        descKey: 'descIpGroups',
        icon: Layers,
      },
      {
        path: '/security-settings',
        labelKey: 'securitySettings',
        descKey: 'descSecuritySettings',
        icon: SlidersHorizontal,
      },
      {
        path: '/pages',
        labelKey: 'pages',
        descKey: 'descPages',
        icon: FileText,
      },
      {
        path: '/access-overview',
        labelKey: 'accessOverview',
        descKey: 'descAccessOverview',
        icon: Activity,
      },
      {
        path: '/access-logs',
        labelKey: 'accessLogs',
        descKey: 'descAccessLogs',
        icon: ScrollText,
      },
      {
        path: '/performance',
        labelKey: 'performance',
        descKey: 'descPerformance',
        icon: Gauge,
      },
    ],
  },
  {
    nameKey: 'groupAdmin',
    items: [
      {
        path: '/admin/users',
        labelKey: 'users',
        descKey: 'descUsers',
        icon: UserRound,
      },
      {
        path: '/admin/tasks',
        labelKey: 'tasks',
        descKey: 'descTasks',
        icon: Layers,
      },
      {
        path: '/admin/files',
        labelKey: 'storage',
        descKey: 'descStorage',
        icon: FolderOpen,
      },
      {
        path: '/admin/database',
        labelKey: 'database',
        descKey: 'descDatabase',
        icon: Database,
      },
      {
        path: '/admin/push',
        labelKey: 'push',
        descKey: 'descPush',
        icon: Bell,
      },
      {
        path: '/admin/security-audit',
        labelKey: 'securityAudit',
        descKey: 'descSecurityAudit',
        icon: FileSearch,
      },
      {
        path: '/admin/logs',
        labelKey: 'logs',
        descKey: 'descLogs',
        icon: Terminal,
      },
      {
        path: '/admin/system',
        labelKey: 'system',
        descKey: 'descSystem',
        icon: ShieldCheck,
      },
      {
        path: '/admin/settings',
        labelKey: 'adminSettings',
        descKey: 'descAdminSettings',
        icon: Settings,
        readOnly: true,
      },
    ],
  },
  {
    nameKey: 'groupDocs',
    items: [
      {
        path: 'https://openflare.cc/',
        labelKey: 'usageDocs',
        descKey: 'descUsageDocs',
        icon: FileText,
      },
    ],
  },
];

interface OtherTabProps {
  configs: Record<string, SystemConfig>;
}

export function OtherTab({ configs }: OtherTabProps) {
  const rt = useTranslations('runtime');

  const queryClient = useQueryClient();
  const t = useTranslations('settings.other');
  const tNav = useTranslations('layout.nav');

  const menuDisplayConfig = useMemo(
    () => parseMenuDisplayConfig(configs['menu_display_config']?.value),
    [configs],
  );

  const updateMenuConfigMutation = useMutation({
    mutationFn: async ({
      path,
      enabled,
    }: {
      path: string;
      enabled: boolean;
    }) => {
      const newConfig = { ...menuDisplayConfig, [path]: enabled };
      const currentCfg = configs['menu_display_config'];
      await services.adminSystemConfig.updateSystemConfig(
        'menu_display_config',
        {
          value: JSON.stringify(newConfig),
          description:
            currentCfg?.description ||
            rt.raw(
              'directory_visibility_configuration_json_string_format_url_8e3c0671',
            ),
        },
      );
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: ['admin', 'system-configs'],
      });
      await queryClient.invalidateQueries({ queryKey: ['public-config'] });
      toast.success(t('menuDisplayUpdated'));
    },
    onError: (error: Error) => {
      toast.error(error.message || t('updateConfigFailed'));
    },
  });

  const handleMenuToggle = (path: string, checked: boolean) => {
    updateMenuConfigMutation.mutate({ path, enabled: checked });
  };

  return (
    <Card>
      <CardHeader className='border-b border-dashed pb-4'>
        <div className='flex items-center gap-2'>
          <div className='p-1.5 rounded-lg bg-primary/10 text-primary'>
            <LayoutList className='size-4' />
          </div>
          <div>
            <CardTitle className='text-base font-semibold'>
              {t('menuDisplayManagement')}
            </CardTitle>
            <CardDescription className='text-xs'>
              {t('menuDisplayManagementDesc')}
            </CardDescription>
          </div>
        </div>
      </CardHeader>
      <CardContent className='pt-6 space-y-6'>
        {MENU_GROUPS.map((group) => (
          <div key={group.nameKey} className='space-y-3'>
            <div className='flex items-center gap-2'>
              <span className='text-xs font-semibold text-muted-foreground tracking-wider uppercase'>
                {t(group.nameKey)}
              </span>
              <div className='h-px bg-border/40 flex-1' />
            </div>
            <div className='grid grid-cols-1 md:grid-cols-2 gap-4'>
              {group.items.map((item) => {
                const Icon = item.icon;
                const isReadOnly = !!item.readOnly;
                const checked = menuDisplayConfig[item.path] !== false;

                return (
                  <div
                    key={item.path}
                    className='flex items-center justify-between gap-4 rounded-xl border border-dashed p-4 bg-card hover:bg-muted/10 hover:border-primary/30 transition-colors'
                  >
                    <div className='space-y-1.5 flex-1 min-w-0 pr-2'>
                      <div className='flex items-center gap-2'>
                        {Icon && (
                          <Icon className='size-4 text-primary shrink-0' />
                        )}
                        <span className='font-medium text-sm text-foreground truncate'>
                          {tNav(item.labelKey)}
                        </span>
                        {isReadOnly && (
                          <span className='text-[9px] px-1.5 py-0.5 rounded bg-muted text-muted-foreground border shrink-0'>
                            {t('notHideable')}
                          </span>
                        )}
                      </div>
                      <p className='text-xs text-muted-foreground leading-normal line-clamp-2'>
                        {t(item.descKey)}
                      </p>
                    </div>
                    <div className='flex items-center'>
                      <Switch
                        aria-label={tNav(item.labelKey)}
                        checked={checked}
                        disabled={
                          isReadOnly || updateMenuConfigMutation.isPending
                        }
                        onCheckedChange={(val) =>
                          handleMenuToggle(item.path, val)
                        }
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        ))}

        <div className='p-3.5 rounded-lg border border-dashed border-primary/20 bg-primary/5 flex items-start gap-2.5'>
          <Info className='size-4 text-primary shrink-0 mt-0.5' />
          <div className='text-xs text-muted-foreground leading-relaxed'>
            <span className='font-semibold text-foreground'>
              {t('securityTipTitle')}
            </span>{' '}
            {t('securityTipDesc')}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
