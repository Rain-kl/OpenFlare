export type InstallChannel = 'stable' | 'canary';

export function controllerChannel(version?: string): InstallChannel {
  const label = version?.trim().toLowerCase() ?? '';
  // Use the same preview channel as Edge auto-updates for prerelease controllers.
  return label === 'dev' ||
    label === 'canary' ||
    /^v?\d+\.\d+\.\d+-[a-z0-9]/.test(label)
    ? 'canary'
    : 'stable';
}

export function quoteShellArgument(value: string) {
  return "'" + value.replaceAll("'", "'\\''") + "'";
}

export function buildEdgeInstallCommand(
  serverUrl: string,
  token: string,
  channel: InstallChannel,
  options:
    | { tokenType: 'node'; ofcPeerPort: number }
    | { tokenType: 'discovery' },
) {
  return [
    'curl -fsSL https://raw.githubusercontent.com/Rain-kl/OpenFlare/main/scripts/install-openflare-edge.sh -o install-openflare-edge.sh && \\',
    `sudo bash install-openflare-edge.sh${channel === 'canary' ? ' canary' : ''} \\`,
    `  --server-url ${quoteShellArgument(serverUrl)} \\`,
    ...(options.tokenType === 'node'
      ? [`  --ofc-peer-port ${options.ofcPeerPort} \\`]
      : []),
    `  --token-type ${options.tokenType} \\`,
    `  --token ${quoteShellArgument(token)}`,
  ].join('\n');
}
