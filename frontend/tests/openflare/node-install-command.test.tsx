import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { expect, it } from 'vitest';
import { InstallCommand } from '@/app/(main)/nodes/components/install-command';
import type { NodeItem } from '@/lib/services/openflare';
import en from '@/messages/en.json';
import {
  buildEdgeInstallCommand,
  controllerChannel,
} from '@/lib/openflare/edge-install';

import {
  buildComputeInstallCommand,
  buildEdgeDockerInstallCommand,
} from '@/app/(main)/nodes/components/node-utils';

it('builds one shell line for installing or updating Compute on either channel', () => {
  const server = 'https://control.example.test';
  const token = "fixture'token";
  const stable = buildComputeInstallCommand(server, token, false);

  expect(stable).not.toMatch(/[\r\n]/);
  expect(stable).toContain("'fixture'\\''token' > \"$workdir/node.token\"");
  expect(stable).toContain(
    `--install-or-update --server-url '${server}' --token-file "$workdir/node.token"`,
  );
  expect(buildComputeInstallCommand(server, token, true)).toBe(
    stable.replace('--install-or-update ', '--install-or-update canary '),
  );
});

it('uses the Edge image channel and includes the ports, volume and node credentials', () => {
  const server = 'https://control.example.test';
  const command = buildEdgeDockerInstallCommand(
    server,
    "fixture'token",
    'canary',
  );

  expect(command).toContain('ghcr.io/rain-kl/openflare-edge:canary');
  expect(command).toContain('--cap-add=NET_RAW');
  expect(command).toContain('-p 80:8080 -p 443:8443');
  expect(command).toContain('-p 19943:19943/udp');
  expect(command).toContain('-p 19944:19944/tcp');
  expect(
    buildEdgeDockerInstallCommand(
      server,
      'fixture-token',
      'canary',
      19943,
      17443,
    ),
  ).toContain('-p 17443:17443/tcp');
  expect(
    buildEdgeDockerInstallCommand(server, 'fixture-token', 'canary', 19943, 0),
  ).not.toContain('/tcp');
  expect(
    buildEdgeDockerInstallCommand(server, 'fixture-token', undefined, 20000),
  ).toContain('-p 20000:20000/udp');
  expect(
    buildEdgeInstallCommand(server, 'fixture-token', 'stable', {
      tokenType: 'node',
      ofcPeerPort: 20000,
    }),
  ).toContain('--ofc-peer-port 20000');
  expect(command).toContain('openflare-edge-data:/var/lib/openflare-edge');
  expect(command).toContain(`OPENFLARE_EDGE_SERVER_URL='${server}'`);
  expect(command).toContain('OPENFLARE_EDGE_TOKEN_TYPE=node');
  expect(command).toContain("OPENFLARE_EDGE_TOKEN='fixture'\\''token'");
  expect(
    buildEdgeDockerInstallCommand(
      server,
      'fixture-token',
      controllerChannel('v3.6.1'),
    ),
  ).toContain('ghcr.io/rain-kl/openflare-edge:latest');
});

it.each([
  ['canary', true],
  ['dev', true],
  ['v4.5.0-canary.123', true],
  ['4.5.0-canary.123', true],
  ['v4.5.0-rc.1', true],
  ['v4.5.0', false],
  ['4.5.0+build.4', false],
])(
  'keeps both Edge installers on the controller channel for %s',
  (version, canary) => {
    const server = 'https://control.example.test';
    const channel = controllerChannel(version);
    for (const options of [
      { tokenType: 'node', ofcPeerPort: 19943 },
      { tokenType: 'discovery' },
    ] as const) {
      const script = buildEdgeInstallCommand(
        server,
        "fixture'token",
        channel,
        options,
      );
      expect(
        script.includes('sudo bash install-openflare-edge.sh canary'),
      ).toBe(canary);
      expect(script).toContain(`--token-type ${options.tokenType}`);
      expect(script).not.toMatch(/--(http|tls)-listen/);
      expect(script).toContain("--token 'fixture'\\''token'");
    }
    expect(buildEdgeDockerInstallCommand(server, 'token', channel)).toContain(
      `openflare-edge:${canary ? 'canary' : 'latest'}`,
    );
  },
);

it('defaults to the controller channel and applies manual selection to both commands', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  });
  client.setQueryData(['openflare', 'public-status'], {
    version: 'v4.5.0-canary.123',
  });
  const user = userEvent.setup();
  const node = {
    node_type: 'edge_node',
    node_id: 'fixture',
    access_token: 'fixture-token',
  } as NodeItem;
  const { container } = render(
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale='en' messages={en} timeZone='UTC'>
        <InstallCommand node={node} />
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
  const commands = () =>
    Array.from(container.querySelectorAll('pre'), (pre) => pre.textContent);
  await waitFor(() =>
    expect(commands()).toEqual([
      expect.stringContaining('install-openflare-edge.sh canary'),
      expect.stringContaining('openflare-edge:canary'),
    ]),
  );
  await user.click(screen.getByTestId('node-install-version'));
  await user.click(await screen.findByTestId('node-install-stable'));
  expect(commands()).toEqual([
    expect.not.stringContaining('install-openflare-edge.sh canary'),
    expect.stringContaining('openflare-edge:latest'),
  ]);
});
