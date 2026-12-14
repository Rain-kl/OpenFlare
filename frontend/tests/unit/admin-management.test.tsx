import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { OtherTab } from '@/app/(main)/admin/settings/components/other-tab';
import { TemplatesManager } from '@/app/(main)/admin/settings/components/templates';
import {
  ManageDetailPanel,
  ManagePage,
} from '@/app/(main)/admin/system/components/manage-panel';
import type { SystemConfig } from '@/lib/services/admin';
import enMessages from '@/messages/en.json';

const mockListTemplates = vi.fn();
const mockDeleteTemplate = vi.fn();
const mockUpdateSystemConfig = vi.fn();

vi.mock('@/lib/services', () => ({
  default: {
    adminTemplate: {
      listTemplates: (...args: unknown[]) => mockListTemplates(...args),
      deleteTemplate: (...args: unknown[]) => mockDeleteTemplate(...args),
      createTemplate: vi.fn(),
      updateTemplate: vi.fn(),
    },
    adminSystemConfig: {
      updateSystemConfig: (...args: unknown[]) =>
        mockUpdateSystemConfig(...args),
    },
  },
}));

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

const messages = {
  ...enMessages,
  runtime: {
    ...enMessages.runtime,
    no_data_497c8569: 'No data',
    loading_d04fcbda: 'Loading',
    ui_loadingLabel: 'Loading',
    saved_e05ddf99: 'Saved',
    save_failed_6309a3bb: 'Save failed',
    unknown_error_13a46616: 'Unknown error',
    deleted_5223f91b: 'Deleted',
    delete_failed_c228558c: 'Delete failed',
    configuration_list_53052147: 'Configuration List',
    confirm_delete_2d61cf17: 'Confirm Delete',
    this_cannot_be_undone_this_will_permanently_8c896756: 'Cannot be undone.',
    cancel_2cd0f3be: 'Cancel',
    confirm_delete_a3ea3c17: 'Delete',
    configuration_info_7f69a860: 'Configuration Info',
    select_a_configuration_to_view_details_ec4949ab: 'Select an item',
    updating_e1d9dd03: 'Updating',
    update_3055a035: 'Save',
    actions_ed31fbb4: 'Actions',
    ui_closeLabel: 'Close',
    for_example_login_email_c7212e1f: 'login_email',
    for_example_login_verification_email_9d28f166: 'Login Email',
    for_example_openflare_login_verification_code_0925e8d4: 'Code',
    for_example_your_code_is_code_valid_44cf273f: 'Your code is {code}',
    h3_message_title_h3_p_message_content_20c91d04: '<h3>Title</h3>',
  },
  common: {
    delete: 'Delete',
    cancel: 'Cancel',
    confirm: 'Confirm',
  },
  layout: {
    ...enMessages.layout,
    nav: {
      ...enMessages.layout.nav,
      dashboard: 'Dashboard',
      nodeList: 'Node List',
      nodePing: 'Node Ping',
      nodeExec: 'Node Exec',
      proxyRoutes: 'Proxy Routes',
      websites: 'Websites',
      certificates: 'Certificates',
      dnsAccounts: 'DNS Accounts',
      dnsResolve: 'DNS Resolve',
      smartDns: 'SmartDNS',
      origins: 'Origins',
      waf: 'WAF',
      ipGroups: 'IP Groups',
      securitySettings: 'Security Settings',
      pages: 'Pages',
      accessLogs: 'Access Logs',
      performance: 'Performance',
      users: 'Users',
      tasks: 'Tasks',
      storage: 'Storage',
      database: 'Database',
      push: 'Push',
      logs: 'Logs',
      system: 'System',
      adminSettings: 'Admin Settings',
      usageDocs: 'Docs',
    },
  },
  settings: {
    ...enMessages.settings,
    other: {
      ...enMessages.settings.other,
      menuDisplayManagement: 'Menu Display',
      menuDisplayManagementDesc: 'Toggle menu items',
      groupBusiness: 'Business',
      groupAdmin: 'Admin',
      groupDocs: 'Docs',
      notHideable: 'Pinned',
      securityTipTitle: 'Notice',
      securityTipDesc: 'Hiding menu does not disable API access.',
      menuDisplayUpdated: 'Updated',
      updateConfigFailed: 'Update failed',
      descDashboard: 'Overview',
      descNodes: 'Nodes',
      descNodePing: 'Ping',
      descNodeExec: 'Exec',
      descProxyRoutes: 'Routes',
      descWebsites: 'Websites',
      descCertificates: 'Certs',
      descDnsAccounts: 'DNS Accounts',
      descDnsResolve: 'DNS Resolve',
      descSmartDns: 'SmartDNS',
      descOrigins: 'Origins',
      descWaf: 'WAF',
      descIpGroups: 'IP Groups',
      descSecuritySettings: 'Security',
      descPages: 'Pages',
      descAccessLogs: 'Access Logs',
      descPerformance: 'Performance',
      descUsers: 'Users',
      descTasks: 'Tasks',
      descStorage: 'Storage',
      descDatabase: 'Database',
      descPush: 'Push',
      descLogs: 'Logs',
      descSystem: 'System',
      descAdminSettings: 'Settings',
      descUsageDocs: 'Docs',
    },
    templates: {
      ...enMessages.settings.templates,
      templateManagement: 'Templates',
      templateManagementDesc: 'Manage message templates',
      addTemplate: 'Add Template',
      systemBuiltIn: 'Built-in',
      custom: 'Custom',
      identifier: 'Key',
      subject: 'Subject',
      editTemplate: 'Edit Template',
      deleteTemplateTitle: 'Delete Template',
      deleteTemplateConfirm: 'Delete {name}?',
      cancel: 'Cancel',
      deleting: 'Deleting...',
      confirmDelete: 'Delete',
      noTemplates: 'No templates',
      addTemplateTitle: 'Create Template',
      templateDesc: 'Template details',
      templateKey: 'Key',
      templateKeyDesc: 'Unique key',
      templateName: 'Name',
      templateNameDesc: 'Display name',
      templateType: 'Type',
      templateTypeDesc: 'Channel type',
      templateSubject: 'Subject',
      templateSubjectDesc: 'Email subject',
      templateDescription: 'Description',
      templateContent: 'Content',
      saving: 'Saving...',
      saveConfig: 'Save',
      templateCreated: 'Created',
      createTemplateFailed: 'Create failed',
      templateSaved: 'Saved',
      updateTemplateFailed: 'Update failed',
      templateDeleted: 'Deleted',
      deleteTemplateFailed: 'Delete failed',
    },
  },
};

function renderWithProviders(ui: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <NextIntlClientProvider locale='en' timeZone='UTC' messages={messages}>
      <QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

describe('F10 admin system configs, templates, and menu management', () => {
  afterEach(() => {
    vi.clearAllMocks();
  });

  it('selects, updates, and confirms deletion in ManagePage', async () => {
    const user = userEvent.setup();
    const onSave = vi.fn().mockResolvedValue(undefined);
    const onDelete = vi.fn().mockResolvedValue(undefined);

    renderWithProviders(
      <ManagePage<{ id: string; value: string }>
        title='System Configs'
        data={[{ id: 'site_name', value: 'OpenFlare' }]}
        loading={false}
        error={null}
        onReload={vi.fn()}
        getInitialEditData={(item) => ({ value: item.value })}
        onSave={onSave}
        onDelete={onDelete}
        getId={(item) => item.id}
        columns={[
          { header: 'Key', cell: (item) => item.id },
          { header: 'Value', cell: (item) => item.value },
        ]}
        renderDetail={({
          selected,
          editData,
          onEditDataChange,
          onSave: save,
        }) => (
          <ManageDetailPanel isEmpty={!selected} onSave={save}>
            <input
              aria-label='Config Value'
              value={editData.value ?? ''}
              onChange={(e) => onEditDataChange('value', e.target.value)}
            />
          </ManageDetailPanel>
        )}
      />,
    );

    await user.click(screen.getByText('site_name'));
    const input = screen.getByLabelText('Config Value');
    await user.clear(input);
    await user.type(input, 'OpenFlare Pro');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => {
      expect(onSave).toHaveBeenCalledWith(
        { id: 'site_name', value: 'OpenFlare' },
        { value: 'OpenFlare Pro' },
      );
    });

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(screen.getByText('Confirm Delete')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() => {
      expect(onDelete).toHaveBeenCalledWith({
        id: 'site_name',
        value: 'OpenFlare',
      });
    });
  });

  it('prevents deleting system templates and confirms custom template deletion', async () => {
    const user = userEvent.setup();
    mockListTemplates.mockResolvedValue([
      {
        id: 1,
        key: 'login_email',
        name: 'Login Email',
        type: 'email',
        content: '<p>Code</p>',
        is_system: true,
      },
      {
        id: 2,
        key: 'custom_alert',
        name: 'Custom Alert',
        type: 'email',
        content: '<p>Alert</p>',
        is_system: false,
      },
    ]);
    mockDeleteTemplate.mockResolvedValue(undefined);

    renderWithProviders(<TemplatesManager />);

    expect(await screen.findByText('Custom Alert')).toBeInTheDocument();
    const deleteButtons = screen.getAllByRole('button', {
      name: 'Delete Template',
    });
    expect(deleteButtons[0]).toBeDisabled();
    expect(deleteButtons[1]).toBeEnabled();

    await user.click(deleteButtons[1]);
    expect(screen.getByText('Delete Custom Alert?')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() => {
      expect(mockDeleteTemplate).toHaveBeenCalledWith('custom_alert');
    });
  });

  it('parses menu display config and updates non-readonly entries in OtherTab', async () => {
    const user = userEvent.setup();
    mockUpdateSystemConfig.mockResolvedValue(undefined);
    const configs: Record<string, SystemConfig> = {
      menu_display_config: {
        key: 'menu_display_config',
        value: JSON.stringify({ '/nodes': false }),
        type: 'system',
        visibility: 1,
        description: 'menu visibility',
        created_at: '',
        updated_at: '',
      },
    };

    renderWithProviders(<OtherTab configs={configs} />);

    const dashboardSwitch = screen.getByRole('switch', { name: 'Dashboard' });
    expect(dashboardSwitch).toBeDisabled();

    const nodesSwitch = screen.getByRole('switch', { name: 'Node List' });
    expect(nodesSwitch).not.toBeChecked();
    await user.click(nodesSwitch);

    await waitFor(() => {
      expect(mockUpdateSystemConfig).toHaveBeenCalledWith(
        'menu_display_config',
        expect.objectContaining({
          value: JSON.stringify({ '/nodes': true }),
        }),
      );
    });
  });
});
