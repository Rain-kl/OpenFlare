import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Globe, Search } from 'lucide-react';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';

import {
  ConfirmDialog,
  DataTableFrame,
  EmptyState,
  KeyValueGrid,
  PageContainer,
  PageHeader,
  SearchInput,
  SectionCard,
  StatusBadge,
} from '@/components/common';
import { CodeBlock } from '@/components/ui/code-block';
import {
  Sidebar,
  SidebarContent,
  SidebarProvider,
} from '@/components/ui/sidebar';

const messages = {
  common: {
    search: 'Search',
    close: 'Close',
    confirm: 'Confirm',
    cancel: 'Cancel',
    delete: 'Delete',
  },
  docs: {
    copied: 'Copied',
  },
  runtime: {
    ui_loadingLabel: 'Loading',
    ui_sidebarLabel: 'Sidebar',
    ui_mobileSidebarDescription: 'Navigation menu',
    ui_toggleSidebar: 'Toggle sidebar',
  },
};

function renderWithIntl(ui: ReactNode) {
  return render(
    <NextIntlClientProvider locale='en' messages={messages}>
      {ui}
    </NextIntlClientProvider>,
  );
}

describe('Project UI component library', () => {
  it('renders PageContainer and PageHeader with heading, description, badge, and actions', () => {
    renderWithIntl(
      <PageContainer>
        <PageHeader
          icon={Globe}
          title='Zones'
          description='Manage domains and edge routing.'
          badge={
            <StatusBadge tone='success' dot>
              Active
            </StatusBadge>
          }
          actions={<button type='button'>Add zone</button>}
        />
      </PageContainer>,
    );

    expect(
      screen.getByRole('heading', { level: 1, name: 'Zones' }),
    ).toBeInTheDocument();
    expect(
      screen.getByText('Manage domains and edge routing.'),
    ).toBeInTheDocument();
    expect(screen.getByText('Active')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Add zone' }),
    ).toBeInTheDocument();
  });

  it('renders SectionCard, DataTableFrame, EmptyState, and KeyValueGrid', () => {
    renderWithIntl(
      <SectionCard title='Overview' description='Summary details'>
        <DataTableFrame
          toolbar={<span>Toolbar</span>}
          footer={<span>Footer</span>}
        >
          <EmptyState
            icon={Search}
            title='No records'
            description='Adjust filters to see results.'
            action={<button type='button'>Reset</button>}
          />
        </DataTableFrame>
        <KeyValueGrid
          items={[
            { label: 'ID', value: 'z-100', mono: true },
            { label: 'Status', value: 'Healthy' },
          ]}
        />
      </SectionCard>,
    );

    expect(screen.getByText('Overview')).toBeInTheDocument();
    expect(screen.getByText('Toolbar')).toBeInTheDocument();
    expect(screen.getByText('Footer')).toBeInTheDocument();
    expect(screen.getByText('No records')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Reset' })).toBeInTheDocument();
    expect(screen.getByText('z-100')).toHaveClass('font-mono');
  });

  it('updates and clears SearchInput value through user interaction', async () => {
    const user = userEvent.setup();
    const onValueChange = vi.fn();
    const onClear = vi.fn();

    const { rerender } = renderWithIntl(
      <SearchInput
        value=''
        onValueChange={onValueChange}
        onClear={onClear}
        placeholder='Filter items'
      />,
    );

    const input = screen.getByPlaceholderText('Filter items');
    await user.type(input, 'edge');
    expect(onValueChange).toHaveBeenCalled();
    expect(
      screen.queryByRole('button', { name: 'Close' }),
    ).not.toBeInTheDocument();

    rerender(
      <NextIntlClientProvider locale='en' messages={messages}>
        <SearchInput
          value='edge'
          onValueChange={onValueChange}
          onClear={onClear}
          placeholder='Filter items'
        />
      </NextIntlClientProvider>,
    );

    await user.click(screen.getByRole('button', { name: 'Close' }));
    expect(onValueChange).toHaveBeenLastCalledWith('');
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it('handles ConfirmDialog confirmation and loading state', async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    const onOpenChange = vi.fn();

    const { rerender } = renderWithIntl(
      <ConfirmDialog
        open
        onOpenChange={onOpenChange}
        title='Delete certificate?'
        description='This action cannot be undone.'
        onConfirm={onConfirm}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(onConfirm).toHaveBeenCalledTimes(1);

    rerender(
      <NextIntlClientProvider locale='en' messages={messages}>
        <ConfirmDialog
          open
          loading
          onOpenChange={onOpenChange}
          title='Delete certificate?'
          onConfirm={onConfirm}
        />
      </NextIntlClientProvider>,
    );

    expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled();
  });

  it('copies CodeBlock contents safely without throwing when clipboard fails', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockRejectedValue(new Error('denied'));
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    renderWithIntl(<CodeBlock code='pnpm test' language='bash' />);

    await user.click(screen.getByRole('button', { name: 'Copied' }));
    expect(writeText).toHaveBeenCalledWith('pnpm test');
  });

  it('keeps SidebarContent scrollable with hidden scrollbar and no ScrollArea scrollbar element', () => {
    const originalMatchMedia = window.matchMedia;
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });

    try {
      const { container } = renderWithIntl(
        <SidebarProvider>
          <Sidebar collapsible='icon'>
            <SidebarContent>
              <div>Navigation items</div>
            </SidebarContent>
          </Sidebar>
        </SidebarProvider>,
      );

      const content = container.querySelector('[data-slot="sidebar-content"]');
      expect(content).not.toBeNull();
      expect(content).toHaveClass('overflow-y-auto', 'hide-scrollbar');
      expect(
        container.querySelector('[data-slot="scroll-area-scrollbar"]'),
      ).toBeNull();
    } finally {
      Object.defineProperty(window, 'matchMedia', {
        configurable: true,
        writable: true,
        value: originalMatchMedia,
      });
    }
  });
});
