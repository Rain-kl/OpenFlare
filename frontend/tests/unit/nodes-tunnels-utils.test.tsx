import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { NodeStatusBadge } from '@/app/(main)/nodes/components/node-status-badge';
import { TunnelStatusBadge } from '@/app/(main)/tunnels/components/tunnel-status-badge';
import {
  buildConnectorInstallScriptCommand,
  getTunnelStatusTone,
  splitCommaOrLineList,
} from '@/app/(main)/tunnels/components/tunnel-utils';

describe('F16 nodes and tunnels status badges & utilities', () => {
  it('renders NodeStatusBadge and TunnelStatusBadge via semantic StatusBadge tokens', () => {
    const { container } = render(
      <div>
        <NodeStatusBadge label='Online' tone='success' />
        <NodeStatusBadge label='Offline' tone='danger' />
        <TunnelStatusBadge label='Degraded' tone='warning' />
        <TunnelStatusBadge label='Active' tone='success' />
      </div>,
    );

    expect(screen.getByText('Online')).toBeInTheDocument();
    expect(screen.getByText('Offline')).toBeInTheDocument();
    expect(screen.getByText('Degraded')).toBeInTheDocument();
    expect(screen.getByText('Active')).toBeInTheDocument();
    expect(container.innerHTML).not.toContain('emerald-');
    expect(container.innerHTML).not.toContain('amber-');
    expect(container.innerHTML).toContain('text-destructive');
  });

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
