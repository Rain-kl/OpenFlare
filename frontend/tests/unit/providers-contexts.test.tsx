import { act, render, screen } from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { describe, expect, it, vi } from 'vitest';

import { BellRingProvider, useBellRing } from '@/contexts/bell-ring-context';
import {
  NotificationSettingsProvider,
  useNotificationSettings,
} from '@/contexts/notification-settings-context';
import { handleContextError } from '@/lib/utils/error-handling';

function BellHarness() {
  const { isRinging, triggerRing } = useBellRing();
  return (
    <div>
      <span data-testid='ringing'>{String(isRinging)}</span>
      <button type='button' onClick={triggerRing}>
        Ring
      </button>
    </div>
  );
}

function NotificationHarness() {
  const { showBell, isMounted, setShowBell } = useNotificationSettings();
  return (
    <div>
      <span data-testid='bell-state'>{`${isMounted}:${showBell}`}</span>
      <button type='button' onClick={() => setShowBell(false)}>
        Hide
      </button>
    </div>
  );
}

describe('F03 providers, contexts, and error handling', () => {
  it('triggers bell ring and cleans up timers on unmount without errors', () => {
    vi.useFakeTimers();
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      cb(0);
      return 1;
    });

    const { unmount } = render(
      <BellRingProvider>
        <BellHarness />
      </BellRingProvider>,
    );

    expect(screen.getByTestId('ringing')).toHaveTextContent('false');
    act(() => {
      screen.getByRole('button', { name: 'Ring' }).click();
    });
    expect(screen.getByTestId('ringing')).toHaveTextContent('true');

    unmount();
    act(() => {
      vi.advanceTimersByTime(700);
    });
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('persists notification settings and recovers gracefully from malformed storage', () => {
    const store = new Map<string, string>();
    const memoryStorage: Storage = {
      get length() {
        return store.size;
      },
      clear: () => store.clear(),
      getItem: (key: string) => store.get(key) ?? null,
      key: (index: number) => Array.from(store.keys())[index] ?? null,
      removeItem: (key: string) => {
        store.delete(key);
      },
      setItem: (key: string, value: string) => {
        store.set(key, value);
      },
    };
    vi.stubGlobal('localStorage', memoryStorage);
    memoryStorage.setItem('notification-settings', '{broken-json');

    render(
      <NextIntlClientProvider locale='en' messages={{}}>
        <NotificationSettingsProvider>
          <NotificationHarness />
        </NotificationSettingsProvider>
      </NextIntlClientProvider>,
    );

    expect(screen.getByTestId('bell-state')).toHaveTextContent('true:true');
    act(() => {
      screen.getByRole('button', { name: 'Hide' }).click();
    });
    expect(screen.getByTestId('bell-state')).toHaveTextContent('true:false');
    expect(memoryStorage.getItem('notification-settings')).toBe(
      JSON.stringify({ showBell: false }),
    );
    vi.unstubAllGlobals();
  });

  it('normalizes unknown errors via handleContextError', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const normalized = handleContextError('raw-failure', 'Fallback message', {
      showToast: false,
      logError: true,
    });
    expect(normalized).toBeInstanceOf(Error);
    expect(normalized.message).toBe('Fallback message');
    errSpy.mockRestore();
  });
});
