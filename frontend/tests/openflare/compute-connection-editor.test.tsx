import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';

import { NodeEditorDialog } from '@/app/(main)/nodes/components/node-editor-dialog';
import { NodeTagService } from '@/lib/services/openflare';
import en from '@/messages/en.json';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it('saves a Compute instance with a region and multiple ordinary tags', async () => {
  const user = userEvent.setup();
  const onSubmit = vi.fn().mockResolvedValue(undefined);
  const tag = {
    color: 'blue',
    description: '',
    default_weight: 100,
    created_at: '',
    updated_at: '',
  } as const;
  vi.spyOn(NodeTagService, 'list').mockResolvedValue([
    { ...tag, id: 1, name: 'Tokyo', slug: 'tokyo', kind: 'region' },
    { ...tag, id: 2, name: 'Fast', slug: 'fast', kind: 'ordinary' },
    { ...tag, id: 3, name: 'Stable', slug: 'stable', kind: 'ordinary' },
  ]);

  render(
    <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
      <QueryClientProvider client={new QueryClient()}>
        <NodeEditorDialog
          open
          node={null}
          nodeType='compute_node'
          submitting={false}
          onClose={() => {}}
          onSubmit={onSubmit}
        />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );

  await user.type(screen.getByLabelText(en.nodes.editor.name), 'Build Worker');
  for (const name of ['Tokyo', 'Fast', 'Stable']) {
    await user.click(await screen.findByRole('checkbox', { name }));
  }
  await user.click(
    screen.getByRole('button', { name: en.compute.createInstance }),
  );
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        node_type: 'compute_node',
        tags: [{ tag_id: 1 }, { tag_id: 2 }, { tag_id: 3 }],
      }),
    ),
  );
  expect(onSubmit.mock.lastCall?.[0]).not.toHaveProperty('network_group');
  expect(onSubmit.mock.lastCall?.[0]).not.toHaveProperty(
    'compute_connection_mode',
  );
});
