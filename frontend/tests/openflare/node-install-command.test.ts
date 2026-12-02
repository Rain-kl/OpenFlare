import { expect, it } from 'vitest';

import {
  buildComputeInstallCommand,
  buildEdgeDockerInstallCommand,
  buildEdgeInstallCommand,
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
  expect(buildEdgeInstallCommand(server, 'fixture-token', 20000)).toContain(
    '--ofc-peer-port 20000',
  );
  expect(command).toContain('openflare-edge-data:/var/lib/openflare-edge');
  expect(command).toContain(`OPENFLARE_EDGE_SERVER_URL='${server}'`);
  expect(command).toContain('OPENFLARE_EDGE_TOKEN_TYPE=node');
  expect(command).toContain("OPENFLARE_EDGE_TOKEN='fixture'\\''token'");
  expect(
    buildEdgeDockerInstallCommand(server, 'fixture-token', 'v3.6.1'),
  ).toContain('ghcr.io/rain-kl/openflare-edge:latest');
});
