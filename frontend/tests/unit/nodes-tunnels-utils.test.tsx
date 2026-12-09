import { describe, expect, it } from 'vitest';

import {
  buildConnectorInstallScriptCommand,
  getTunnelStatusTone,
  splitCommaOrLineList,
} from '@/app/(main)/tunnels/components/tunnel-utils';

describe('F16 tunnel status utilities', () => {
  it('maps tunnel statuses to semantic tones and parses multi-entry input', () => {
    expect(getTunnelStatusTone('online')).toBe('success');
    expect(getTunnelStatusTone('draining')).toBe('warning');
    expect(getTunnelStatusTone('quarantined')).toBe('danger');
    expect(getTunnelStatusTone('unknown')).toBe('info');

    expect(
      splitCommaOrLineList(' a.example.com, b.example.com\n c.example.com '),
    ).toEqual(['a.example.com', 'b.example.com', 'c.example.com']);

    expect(
      buildConnectorInstallScriptCommand(
        'https://panel.example.com/',
        'oftok1_abc',
      ),
    ).toContain("--token 'oftok1_abc'");
  });
});
