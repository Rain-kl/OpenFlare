import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import zhCN from '@/messages/zh-CN.json';

import type { CountryLatencyDatum } from './country-heat';
import { LatencyStageMap } from './latency-stage-map';

let lastEChartsOption: Record<string, unknown> | null = null;

vi.mock('echarts-for-react/lib/core', () => ({
  default: ({ option }: { option: Record<string, unknown> }) => {
    lastEChartsOption = option;
    return <div data-testid='echarts-latency-map' />;
  },
}));

vi.mock('./world-map-registry', () => ({
  ensureWorldMapRegistered: () => true,
}));

vi.mock('./dotted-globe', () => ({
  DottedGlobe: () => <div data-testid='dotted-latency-globe' />,
}));

vi.mock('./use-map-palette', () => ({
  useMapPalette: () => ({
    background: '#ffffff',
    surface: '#f4f4f5',
    border: '#e4e4e7',
    land: '#a1a1aa',
    source: '#c2410c',
    label: '#18181b',
  }),
}));

describe('LatencyStageMap', () => {
  beforeEach(() => {
    lastEChartsOption = null;
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1);
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {});
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
      configurable: true,
      get: () => 640,
    });
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
      configurable: true,
      get: () => 400,
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('defaults to 2D map, locks scaleLimit min zoom at 1, and can switch to 3D globe', async () => {
    const user = userEvent.setup();
    const countryLatency = new Map<string, CountryLatencyDatum>([
      [
        'Japan',
        {
          name: 'Japan',
          requestCount: 100,
          avgTcpRttMs: 18.2,
          hasBoundary: true,
          coordinate: [138.25, 36.2],
        },
      ],
    ]);

    render(
      <NextIntlClientProvider
        locale='zh-CN'
        messages={zhCN}
        timeZone='Asia/Shanghai'
      >
        <LatencyStageMap countryLatency={countryLatency} />
      </NextIntlClientProvider>,
    );

    expect(screen.getByTestId('echarts-latency-map')).toBeInTheDocument();
    expect(lastEChartsOption?.geo).toMatchObject({
      zoom: 1,
      scaleLimit: { min: 1, max: 2.5 },
    });

    const switchTo3d = screen.getByRole('button', {
      name: '切换为 3D 地球',
    });
    await user.click(switchTo3d);

    expect(screen.getByTestId('dotted-latency-globe')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: '切换为 2D 平面地图' }),
    ).toBeInTheDocument();
  });
});
