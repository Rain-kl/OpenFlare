import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { isLogStorageDisabledMessage } from '@/app/(main)/admin/logs/components/log-storage-error';
import { UserFileManager } from '@/app/(main)/files/components/user-file-manager';
import { FileMimeIcon } from '@/components/common';
import { formatFileSize, getFileUrl } from '@/lib/services/upload/utils';
import { buildTaskPayload } from '@/lib/task-param-utils';
import enMessages from '@/messages/en.json';

const mockListMyUploads = vi.fn();
const mockDeleteMyFile = vi.fn();

vi.mock('@/lib/services', () => ({
  default: {
    upload: {
      listMyUploads: (...args: unknown[]) => mockListMyUploads(...args),
      deleteMyFile: (...args: unknown[]) => mockDeleteMyFile(...args),
      uploadFile: vi.fn(),
      getDownloadUrl: (id: string) => `/f/${id}?download=1`,
    },
  },
  formatFileSize: (bytes: number) => `${bytes} B`,
}));

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

const messages = {
  ...enMessages,
  common: {
    ...enMessages.common,
    search: 'Search',
    close: 'Close',
    cancel: 'Cancel',
    delete: 'Delete',
    confirm: 'Confirm',
  },
  files: {
    searchPlaceholder: 'Search files',
    private: 'Private',
    public: 'Public',
    uploading: 'Uploading...',
    uploadFile: 'Upload File',
    noFiles: 'No files',
    noMatchingFiles: 'No matching files',
    uploadFirstFile: 'Upload your first file',
    selectFileUpload: 'Select File',
    downloadFile: 'Download',
    deleteFile: 'Delete',
    prevPage: 'Previous',
    nextPage: 'Next',
    confirmDeleteFile: 'Delete File',
    confirmDeleteFileDesc: 'Delete {name}?',
    cancel: 'Cancel',
    confirmDelete: 'Delete',
    deleteSuccess: 'Deleted',
    deleteFailed: 'Delete failed',
    uploadSuccess: 'Uploaded',
    uploadFailed: 'Upload failed',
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

describe('F11 ops, tasks, logs, and files', () => {
  afterEach(() => {
    vi.clearAllMocks();
  });

  it('builds typed task payloads and rejects invalid numbers/booleans', () => {
    const params = [
      {
        name: 'target',
        label: 'Target',
        type: 'string' as const,
        required: true,
        placeholder: '',
        description: '',
      },
      {
        name: 'batch',
        label: 'Batch',
        type: 'number' as const,
        required: false,
        placeholder: '',
        description: '',
      },
      {
        name: 'dry_run',
        label: 'Dry Run',
        type: 'boolean' as const,
        required: false,
        placeholder: '',
        description: '',
      },
    ];

    expect(buildTaskPayload(params, { target: '', batch: '' })).toEqual({
      payload: null,
      error: expect.any(String),
    });

    expect(
      buildTaskPayload(params, { target: 'clickhouse', batch: 'abc' }),
    ).toEqual({
      payload: null,
      error: expect.any(String),
    });

    expect(
      buildTaskPayload(params, {
        target: 'clickhouse',
        batch: '500',
        dry_run: 'true',
      }),
    ).toEqual({
      payload: JSON.stringify({
        target: 'clickhouse',
        batch: 500,
        dry_run: true,
      }),
      error: null,
    });

    expect(
      buildTaskPayload(params, {
        target: 'postgres',
        batch: '',
        dry_run: '',
      }),
    ).toEqual({
      payload: JSON.stringify({ target: 'postgres' }),
      error: null,
    });
  });

  it('formats file URLs, sizes, MIME icons, and detects disabled log storage errors', () => {
    expect(getFileUrl(null)).toBeNull();
    expect(getFileUrl('42')).toBe('/f/42');
    expect(getFileUrl('42', 'medium')).toBe('/f/42?quality=medium');
    expect(formatFileSize(0)).toBe('0 B');
    expect(formatFileSize(1536)).toBe('1.5 KB');

    const { container } = render(
      <>
        <FileMimeIcon mimeType='image/png' />
        <FileMimeIcon mimeType='application/zip' />
        <FileMimeIcon mimeType='text/plain' />
      </>,
    );
    expect(container.querySelectorAll('svg')).toHaveLength(3);

    expect(isLogStorageDisabledMessage('ClickHouse is disabled')).toBe(true);
    expect(isLogStorageDisabledMessage('network timeout')).toBe(false);
  });

  it('lists and deletes files via ConfirmDialog in UserFileManager', async () => {
    const user = userEvent.setup();
    mockListMyUploads.mockResolvedValue({
      items: [
        {
          id: 'file-1',
          file_name: 'report.pdf',
          file_size: 2048,
          mime_type: 'application/pdf',
          access_mode: 0,
          created_at: '2026-06-01T00:00:00Z',
        },
      ],
      total: 1,
    });
    mockDeleteMyFile.mockResolvedValue(undefined);

    renderWithProviders(<UserFileManager />);

    expect(await screen.findByText('report.pdf')).toBeInTheDocument();
    expect(screen.getAllByText('Private').length).toBeGreaterThanOrEqual(1);

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(screen.getByText('Delete report.pdf?')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() => {
      expect(mockDeleteMyFile).toHaveBeenCalledWith('file-1');
    });
  });
});
