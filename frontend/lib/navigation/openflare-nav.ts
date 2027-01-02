import type { LucideIcon } from 'lucide-react';
import {
  Bell,
  Cpu,
  Database,
  FileSearch,
  FileText,
  FolderOpen,
  Gauge,
  Globe,
  Globe2,
  Inbox,
  Layers,
  LayoutDashboard,
  Network,
  Radar,
  Route,
  Server,
  Settings,
  ShieldAlert,
  ShieldCheck,
  UserRound,
  Workflow,
} from 'lucide-react';

export interface OpenFlareNavItem {
  titleKey: string;
  url: string;
  icon: LucideIcon;
  /** 子页面在侧栏中仍高亮父级菜单项 */
  childUrls?: string[];
}

export interface OpenFlareNavSubItem {
  adminOnly?: boolean;
  titleKey: string;
  url: string;
  childUrls?: string[];
  exact?: boolean;
}

export interface OpenFlareNavGroup {
  titleKey: string;
  icon: LucideIcon;
  items: OpenFlareNavSubItem[];
}

export type OpenFlareSidebarNavEntry =
  | ({ kind: 'item' } & OpenFlareNavItem)
  | ({ kind: 'group' } & OpenFlareNavGroup);

export const computeInstancesPath = '/nodes/compute';

/** 边缘节点折叠组 */
export const openflareNodeNavGroup: OpenFlareNavGroup = {
  titleKey: 'nodes',
  icon: Server,
  items: [
    {
      titleKey: 'nodeList',
      url: '/nodes',
      exact: true,
      childUrls: ['/nodes/detail'],
    },
    { titleKey: 'nodeObservability', url: '/nodes/observability' },
    { titleKey: 'nodePing', url: '/nodes/ping' },
    { titleKey: 'nodeExec', url: '/nodes/exec' },
  ],
};

export const openflareComputeNavGroup: OpenFlareNavGroup = {
  titleKey: 'compute',
  icon: Cpu,
  items: [
    { titleKey: 'computeInstances', url: computeInstancesPath },
    {
      titleKey: 'computeApplications',
      url: '/compute',
      exact: true,
      childUrls: ['/compute/detail'],
    },
  ],
};

/** 网络工具折叠组 */
export const openflareNetworkToolsNavGroup: OpenFlareNavGroup = {
  titleKey: 'networkTools',
  icon: Radar,
  items: [
    { titleKey: 'netToolsPing', url: '/network-tools/ping' },
    { titleKey: 'netToolsTraceroute', url: '/network-tools/traceroute' },
    { titleKey: 'netToolsAsn', url: '/network-tools/asn' },
    { titleKey: 'netToolsDns', url: '/network-tools/dns' },
    { titleKey: 'netToolsQuality', url: '/network-tools/quality' },
  ],
};

/** 安全性折叠组 */
export const openflareSecurityNavGroup: OpenFlareNavGroup = {
  titleKey: 'security',
  icon: ShieldCheck,
  items: [
    { titleKey: 'waf', url: '/waf' },
    { titleKey: 'attackProtection', url: '/attack-protection' },
    { titleKey: 'securitySettings', url: '/security-settings' },
  ],
};

/** 威胁情报：保留旧入口 URL 与逐项展示设置。 */
export const openflareThreatIntelNavGroup: OpenFlareNavGroup = {
  titleKey: 'threatIntel',
  icon: ShieldAlert,
  items: [
    { titleKey: 'attackLogs', url: '/attack-logs' },
    { titleKey: 'accessLogs', url: '/access-logs' },
    { titleKey: 'ipProfiles', url: '/ip-profiles', adminOnly: true },
    { titleKey: 'ipGroups', url: '/ip-groups' },
    {
      titleKey: 'intelligenceSettings',
      url: '/intelligence-settings',
      adminOnly: true,
    },
  ],
};

export function visibleGroupItems(
  group: OpenFlareNavGroup,
  display: Record<string, boolean>,
  admin: boolean,
) {
  return group.items.filter(
    (item) => display[item.url] !== false && (!item.adminOnly || admin),
  );
}

/** 网站管理折叠组 */
export const openflareWebsiteNavGroup: OpenFlareNavGroup = {
  titleKey: 'websites',
  icon: Globe,
  items: [
    { titleKey: 'websites', url: '/websites', childUrls: ['/websites/detail'] },
    { titleKey: 'certificates', url: '/certificates' },
    { titleKey: 'origins', url: '/origins', childUrls: ['/origins/detail'] },
    {
      titleKey: 'responses',
      url: '/responses',
      childUrls: [
        '/responses/error-page/edit',
        '/responses/error-page/preview',
        '/responses/offline/edit',
        '/responses/offline/preview',
      ],
    },
    { titleKey: 'cacheAnalytics', url: '/cache-analytics' },
  ],
};

/** DNS 解析管理折叠组 */
export const openflareDNSNavGroup: OpenFlareNavGroup = {
  titleKey: 'dns',
  icon: Globe2,
  items: [
    {
      titleKey: 'dnsResolve',
      url: '/cloudflare',
      childUrls: ['/cloudflare/groups'],
    },
    {
      titleKey: 'dnsAccounts',
      url: '/dns-accounts',
      childUrls: ['/dns/settings', '/cloudflare/settings'],
    },
    { titleKey: 'smartDns', url: '/dns/smartdns' },
  ],
};

/**
 * OpenFlare 侧栏导航顺序（单一配置源）。
 * 调整菜单顺序或折叠组位置时，只需修改此数组。
 */
export const openflareSidebarNav: OpenFlareSidebarNavEntry[] = [
  { kind: 'item', titleKey: 'dashboard', url: '/', icon: LayoutDashboard },
  { kind: 'group', ...openflareNodeNavGroup },
  {
    kind: 'item',
    titleKey: 'networkTopology',
    url: '/network-topology',
    icon: Workflow,
  },
  {
    kind: 'item',
    titleKey: 'tunnels',
    url: '/tunnels',
    icon: Network,
    childUrls: ['/tunnels/detail'],
  },
  {
    kind: 'item',
    titleKey: 'proxyRoutes',
    url: '/proxy-routes',
    icon: Route,
    childUrls: ['/proxy-routes/detail'],
  },
  { kind: 'group', ...openflareWebsiteNavGroup },
  { kind: 'group', ...openflareComputeNavGroup },
  {
    kind: 'item',
    titleKey: 'pages',
    url: '/pages',
    icon: FileText,
    childUrls: ['/pages/detail'],
  },
  { kind: 'group', ...openflareDNSNavGroup },
  { kind: 'group', ...openflareNetworkToolsNavGroup },
  { kind: 'group', ...openflareSecurityNavGroup },
  { kind: 'group', ...openflareThreatIntelNavGroup },
  { kind: 'item', titleKey: 'performance', url: '/performance', icon: Gauge },
];

/** 扁平菜单项（供路由判断等逻辑复用） */
export const openflareNavItems: OpenFlareNavItem[] = openflareSidebarNav
  .filter(
    (entry): entry is { kind: 'item' } & OpenFlareNavItem =>
      entry.kind === 'item',
  )
  .map((entry) => {
    const { kind, ...item } = entry;
    void kind;
    return item;
  });

/** 网站模块页内二级导航 */
export const openflareWebsiteSubNav = [
  { titleKey: 'websites', url: '/websites' },
  { titleKey: 'certificates', url: '/certificates' },
  { titleKey: 'responses', url: '/responses' },
  { titleKey: 'cacheAnalytics', url: '/cache-analytics' },
] as const;

/** DNS 模块页内二级导航 */
export const openflareDNSSubNav = [
  { titleKey: 'dnsResolve', url: '/cloudflare' },
  { titleKey: 'dnsAccounts', url: '/dns-accounts' },
  { titleKey: 'smartDns', url: '/dns/smartdns' },
] as const;

const nonConsoleRoutePrefixes = [
  '/admin',
  '/settings',
  '/files',
  '/home',
  '/login',
  '/register',
  '/docs',
];

export function matchesNavPath(
  pathname: string,
  url: string,
  childUrls?: string[],
  exact?: boolean,
): boolean {
  if (url === '/') {
    return pathname === '/';
  }

  if (exact) {
    if (pathname === url) {
      return true;
    }
  } else if (pathname === url || pathname.startsWith(`${url}/`)) {
    return true;
  }

  return (childUrls ?? []).some(
    (childUrl) => pathname === childUrl || pathname.startsWith(`${childUrl}/`),
  );
}

export function isNavGroupActive(
  pathname: string,
  group: OpenFlareNavGroup,
): boolean {
  return group.items.some((item) =>
    matchesNavPath(pathname, item.url, item.childUrls, item.exact),
  );
}

/** 判断当前路径是否属于 OpenFlare 业务控制台 */
export function isOpenFlareConsoleRoute(pathname: string): boolean {
  if (
    nonConsoleRoutePrefixes.some(
      (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`),
    )
  ) {
    return false;
  }

  return openflareSidebarNav.some((entry) => {
    if (entry.kind === 'group') {
      return isNavGroupActive(pathname, entry);
    }

    return matchesNavPath(pathname, entry.url, entry.childUrls);
  });
}

export interface SidebarSectionNavItem {
  titleKey: string;
  url: string;
  icon: LucideIcon;
  external?: boolean;
}

/** 管理员侧栏菜单项 */
export const openflareAdminNavItems: SidebarSectionNavItem[] = [
  { titleKey: 'users', url: '/admin/users', icon: UserRound },
  { titleKey: 'inbox', url: '/admin/inbox', icon: Inbox },
  { titleKey: 'tasks', url: '/admin/tasks', icon: Layers },
  { titleKey: 'storage', url: '/admin/files', icon: FolderOpen },
  { titleKey: 'database', url: '/admin/database', icon: Database },
  { titleKey: 'push', url: '/admin/push', icon: Bell },
  {
    titleKey: 'securityAudit',
    url: '/admin/security-audit',
    icon: FileSearch,
  },
  { titleKey: 'system', url: '/admin/system', icon: ShieldCheck },
  { titleKey: 'adminSettings', url: '/admin/settings', icon: Settings },
];

/** 文档侧栏菜单项 */
export const openflareDocNavItems: SidebarSectionNavItem[] = [
  {
    titleKey: 'usageDocs',
    url: 'https://openflare.cc/',
    icon: FileText,
    external: true,
  },
];

/** 解析公开配置中的菜单显示开关 JSON */
export function parseMenuDisplayConfig(
  raw: string | undefined,
): Record<string, boolean> {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {};
    }

    return Object.entries(parsed).reduce<Record<string, boolean>>(
      (result, [key, value]) => {
        if (typeof value === 'boolean') {
          result[key] = value;
        }
        return result;
      },
      {},
    );
  } catch {
    return {};
  }
}
