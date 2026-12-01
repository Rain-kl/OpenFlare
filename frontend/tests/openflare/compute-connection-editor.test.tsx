import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, expect, it, vi } from 'vitest';

import { NodeEditorDialog } from '@/app/(main)/nodes/components/node-editor-dialog';
import { TunnelService } from '@/lib/services/openflare';
import en from '@/messages/en.json';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it('defaults to the local Edge and saves a relay pool only in relay mode', async () => {
  HTMLElement.prototype.hasPointerCapture = vi.fn(() => false);
  HTMLElement.prototype.setPointerCapture = vi.fn();
  HTMLElement.prototype.releasePointerCapture = vi.fn();
  HTMLElement.prototype.scrollIntoView = vi.fn();
  const user = userEvent.setup();
  const onSubmit = vi.fn().mockResolvedValue(undefined);
  const pools = vi.spyOn(TunnelService, 'listPools').mockResolvedValue([
    {
      id: 10,
      pool_key: 'tokyo',
      name: 'Tokyo',
      is_default: false,
      description: '',
      region: '',
      routing_policy: {},
      relay_count: 1,
      tunnel_count: 0,
      created_at: '',
      updated_at: '',
    },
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

  const labels = en.compute;
  const mode = screen.getByRole('combobox', { name: labels.connectionMode });
  expect(mode).toHaveTextContent(labels.connectionModes.local_unix);
  expect(
    screen.queryByLabelText(labels.directEndpoint),
  ).not.toBeInTheDocument();
  expect(pools).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText(en.nodes.editor.name), {
    target: { value: 'Build Worker' },
  });
  const save = screen.getByRole('button', { name: labels.createInstance });
  await user.click(save);
  await waitFor(() =>
    expect(onSubmit).toHaveBeenLastCalledWith(
      expect.objectContaining({ compute_connection_mode: 'local_unix' }),
    ),
  );
  expect(onSubmit.mock.lastCall?.[0]).not.toHaveProperty(
    'compute_relay_pool_id',
  );

  await user.click(mode);
  await user.click(
    screen.getByRole('option', { name: labels.connectionModes.relay }),
  );
  const pool = await screen.findByRole('combobox', { name: labels.relayPool });
  await waitFor(() => expect(pool).toBeEnabled());
  await user.click(save);
  expect(await screen.findByText(labels.relayPoolRequired)).toBeInTheDocument();
  expect(onSubmit).toHaveBeenCalledTimes(1);
  await user.click(pool);
  await user.click(screen.getByRole('option', { name: 'Tokyo (tokyo)' }));
  await user.click(save);
  await waitFor(() =>
    expect(onSubmit).toHaveBeenLastCalledWith(
      expect.objectContaining({
        compute_connection_mode: 'relay',
        compute_relay_pool_id: 10,
      }),
    ),
  );

  await user.click(mode);
  await user.click(
    screen.getByRole('option', { name: labels.connectionModes.direct }),
  );
  expect(
    screen.queryByRole('combobox', { name: labels.relayPool }),
  ).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText(labels.directEndpoint), {
    target: { value: 'https://compute.example.test' },
  });
  await user.click(save);
  await waitFor(() =>
    expect(onSubmit).toHaveBeenLastCalledWith(
      expect.objectContaining({
        compute_connection_mode: 'direct',
        compute_direct_url: 'https://compute.example.test',
      }),
    ),
  );
  expect(onSubmit.mock.lastCall?.[0]).not.toHaveProperty(
    'compute_relay_pool_id',
  );
});
