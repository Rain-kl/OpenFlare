'use client';

import ReactEChartsCore from 'echarts-for-react/lib/core';
import type { EChartsCoreOption } from 'echarts/core';
import * as echarts from 'echarts/core';
import { ScatterChart } from 'echarts/charts';
import { GeoComponent, TooltipComponent } from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';
import { Globe, Map as MapIcon } from 'lucide-react';
import { useTheme } from 'next-themes';
import { useTranslations } from 'next-intl';
import { useEffect, useMemo, useRef, useState } from 'react';

import { EmptyState } from '@/components/common';
import { Button } from '@/components/ui/button';
import { getFormattingLocale } from '@/i18n/format';

import type { CountryHeat, CountryLatencyDatum } from './country-heat';
import { DottedGlobe } from './dotted-globe';
import { useMapPalette } from './use-map-palette';
import { ensureWorldMapRegistered } from './world-map-registry';

echarts.use([GeoComponent, TooltipComponent, ScatterChart, CanvasRenderer]);

export type LatencyTier = 'deep_green' | 'light_green' | 'yellow' | 'red';

export function getLatencyTier(ms: number): LatencyTier {
  if (ms < 100) return 'deep_green';
  if (ms < 170) return 'light_green';
  if (ms < 300) return 'yellow';
  return 'red';
}

export function formatLatencyMs(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) {
    return '—';
  }
  if (ms < 1000) {
    return `${ms.toFixed(1)} ms`;
  }
  return `${(ms / 1000).toFixed(2)} s`;
}

function escapeHtml(text: string): string {
  return text
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

const TIER_COLORS: Record<
  'light' | 'dark',
  Record<LatencyTier, { area: string; dot: string }>
> = {
  light: {
    deep_green: { area: 'rgba(21, 128, 61, 0.62)', dot: '#15803d' },
    light_green: { area: 'rgba(74, 222, 128, 0.58)', dot: '#4ade80' },
    yellow: { area: 'rgba(234, 179, 8, 0.6)', dot: '#eab308' },
    red: { area: 'rgba(239, 68, 68, 0.66)', dot: '#ef4444' },
  },
  dark: {
    deep_green: { area: 'rgba(16, 185, 129, 0.58)', dot: '#10b981' },
    light_green: { area: 'rgba(134, 239, 172, 0.54)', dot: '#86efac' },
    yellow: { area: 'rgba(250, 204, 21, 0.6)', dot: '#facc15' },
    red: { area: 'rgba(248, 113, 113, 0.68)', dot: '#f87171' },
  },
};

function FlatLatencyMap({
  countryLatency,
}: {
  countryLatency: Map<string, CountryLatencyDatum>;
}) {
  const tm = useTranslations('dashboard.map');
  const tl = useTranslations('dashboard.latency');
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';
  const themePalette = useMapPalette();
  const chartContainerRef = useRef<HTMLDivElement | null>(null);
  const [mapReady] = useState(() => ensureWorldMapRegistered());
  const [containerSize, setContainerSize] = useState({ width: 0, height: 0 });

  useEffect(() => {
    if (!mapReady) {
      return;
    }

    const container = chartContainerRef.current;
    if (!container) {
      return;
    }

    const updateSize = () => {
      const nextWidth = container.clientWidth;
      const nextHeight = container.clientHeight;
      if (nextWidth <= 0 || nextHeight <= 0) {
        return;
      }
      setContainerSize((previous) =>
        previous.width === nextWidth && previous.height === nextHeight
          ? previous
          : { width: nextWidth, height: nextHeight },
      );
    };

    updateSize();
    const frameId = window.requestAnimationFrame(updateSize);

    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', updateSize);
      return () => {
        window.cancelAnimationFrame(frameId);
        window.removeEventListener('resize', updateSize);
      };
    }

    const observer = new ResizeObserver(() => {
      updateSize();
    });
    observer.observe(container);

    return () => {
      window.cancelAnimationFrame(frameId);
      observer.disconnect();
    };
  }, [mapReady]);

  const mapPalette = useMemo(
    () =>
      isDark
        ? {
            areaColor: themePalette?.surface ?? '#1e293b',
            borderColor: themePalette?.border ?? 'rgba(148,163,184,0.32)',
          }
        : {
            areaColor: themePalette?.surface ?? '#e2e8f0',
            borderColor: themePalette?.border ?? 'rgba(100,116,139,0.45)',
          },
    [isDark, themePalette],
  );

  const computedLayoutSize = Math.min(
    containerSize.width * 0.94,
    containerSize.height * 1.8,
  );

  const mapOption = useMemo<EChartsCoreOption>(() => {
    const scheme = isDark ? TIER_COLORS.dark : TIER_COLORS.light;
    const locale = getFormattingLocale();

    const buildTooltipHtml = (item: CountryLatencyDatum) => {
      const lines = [
        `<div style="font-weight:600;margin-bottom:4px;">${escapeHtml(item.name)}</div>`,
        `<div>${escapeHtml(
          tl('avgTcpRttLabel', { value: formatLatencyMs(item.avgTcpRttMs) }),
        )}</div>`,
        `<div>${escapeHtml(
          tl('requestsCount', {
            count: item.requestCount.toLocaleString(locale),
          }),
        )}</div>`,
      ];
      return lines.join('');
    };

    const countryRegions = [...countryLatency.values()]
      .filter((item) => item.hasBoundary)
      .map((item) => {
        const tier = getLatencyTier(item.avgTcpRttMs);
        return {
          name: item.name,
          itemStyle: { areaColor: scheme[tier].area },
          tooltip: { show: true, formatter: () => buildTooltipHtml(item) },
        };
      });

    const markers = [...countryLatency.values()].flatMap((item) => {
      if (item.hasBoundary || !item.coordinate) {
        return [];
      }
      const tier = getLatencyTier(item.avgTcpRttMs);
      return [
        {
          name: item.name,
          value: item.coordinate,
          symbolSize: Math.max(
            8,
            Math.min(16, 8 + Math.log10(item.requestCount + 1) * 2.5),
          ),
          itemStyle: {
            color: scheme[tier].dot,
            borderColor: scheme[tier].dot,
            borderWidth: 1.5,
            opacity: 0.9,
          },
          tooltip: {
            show: true,
            formatter: () => buildTooltipHtml(item),
          },
        },
      ];
    });

    return {
      animation: false,
      backgroundColor: 'transparent',
      tooltip: {
        trigger: 'item',
        transitionDuration: 0,
        backgroundColor: isDark
          ? 'rgba(24,24,27,0.96)'
          : 'rgba(255,255,255,0.98)',
        borderColor: isDark ? 'rgba(63,63,70,0.8)' : 'rgba(228,228,231,0.9)',
        borderWidth: 1,
        textStyle: {
          color: isDark ? '#fafafa' : '#18181b',
          fontSize: 12,
        },
        formatter: () => '',
      },
      geo: {
        map: 'world',
        roam: true,
        tooltip: { show: false },
        layoutCenter: ['50%', '50%'],
        layoutSize: computedLayoutSize,
        zoom: 1,
        scaleLimit: {
          min: 1,
          max: 2.5,
        },
        regions: countryRegions,
        itemStyle: {
          areaColor: mapPalette.areaColor,
          borderColor: mapPalette.borderColor,
          borderWidth: 0.7,
        },
        emphasis: {
          disabled: true,
        },
      },
      series: [
        {
          type: 'scatter',
          coordinateSystem: 'geo',
          data: markers,
          z: 2,
          tooltip: { show: true },
        },
      ],
    };
  }, [computedLayoutSize, countryLatency, isDark, mapPalette, tl]);

  if (!mapReady) {
    return (
      <div className='flex h-full items-center justify-center'>
        <EmptyState
          title={tm('loadFailed')}
          description={tm('loadFailedDesc')}
        />
      </div>
    );
  }

  const chartReady = containerSize.width > 0 && containerSize.height > 0;

  return (
    <div ref={chartContainerRef} className='h-full min-h-0 w-full'>
      {chartReady ? (
        <ReactEChartsCore
          echarts={echarts}
          option={mapOption}
          notMerge
          lazyUpdate
          opts={{ renderer: 'canvas' }}
          style={{
            height: containerSize.height,
            width: containerSize.width,
          }}
        />
      ) : (
        <div className='flex h-full items-center justify-center'>
          <EmptyState
            title={tm('loading')}
            description={tm('measuring')}
            iconSize='sm'
          />
        </div>
      )}
    </div>
  );
}

export function LatencyStageMap({
  countryLatency,
}: {
  countryLatency: Map<string, CountryLatencyDatum>;
}) {
  const tm = useTranslations('dashboard.map');
  const tl = useTranslations('dashboard.latency');
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';
  const [mode, setMode] = useState<'3d' | '2d'>('2d');

  const latencyHeat = useMemo<Map<string, CountryHeat>>(() => {
    const scheme = isDark ? TIER_COLORS.dark : TIER_COLORS.light;
    const locale = getFormattingLocale();
    const maxRequests = Math.max(
      1,
      ...[...countryLatency.values()].map((item) => item.requestCount),
    );
    return new Map(
      [...countryLatency.entries()].map(([key, item]) => [
        key,
        {
          name: item.name,
          value: item.requestCount,
          intensity: Math.max(0.35, Math.sqrt(item.requestCount / maxRequests)),
          hasBoundary: item.hasBoundary,
          coordinate: item.coordinate,
          color: scheme[getLatencyTier(item.avgTcpRttMs)].dot,
          tooltip: [
            tl('avgTcpRttLabel', { value: formatLatencyMs(item.avgTcpRttMs) }),
            tl('requestsCount', {
              count: item.requestCount.toLocaleString(locale),
            }),
          ],
        },
      ]),
    );
  }, [countryLatency, isDark, tl]);

  return (
    <div className='flex h-full min-h-0 flex-col gap-3'>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{tl('mapTitle')}</span>
        <div className='flex items-center gap-2'>
          <span className='hidden text-xs text-muted-foreground sm:inline'>
            {tl('mapHint')}
          </span>
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            className='size-7 shrink-0 text-muted-foreground hover:bg-transparent hover:text-foreground'
            onClick={() => setMode((prev) => (prev === '3d' ? '2d' : '3d'))}
            aria-label={tm(mode === '3d' ? 'switchTo2d' : 'switchTo3d')}
            title={tm(mode === '3d' ? 'switchTo2d' : 'switchTo3d')}
          >
            {mode === '3d' ? (
              <MapIcon className='size-4' />
            ) : (
              <Globe className='size-4' />
            )}
          </Button>
        </div>
      </div>
      <div className='relative min-h-0 flex-1'>
        {mode === '3d' ? (
          <DottedGlobe nodes={[]} countryHeat={latencyHeat} />
        ) : (
          <FlatLatencyMap countryLatency={countryLatency} />
        )}
      </div>
    </div>
  );
}
