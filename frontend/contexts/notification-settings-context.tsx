'use client';

import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react';

interface NotificationSettingsContextType {
  showBell: boolean;
  isMounted: boolean;
  setShowBell: (value: boolean) => void;
}

const NotificationSettingsContext = createContext<
  NotificationSettingsContextType | undefined
>(undefined);

const STORAGE_KEY = 'notification-settings';

interface StoredSettings {
  showBell: boolean;
}

export function NotificationSettingsProvider({
  children,
}: {
  children: ReactNode;
}) {
  const [showBell, setShowBellState] = useState(true);
  const [mounted, setMounted] = useState(false);

  useEffect(() => {
    try {
      const stored = localStorage.getItem(STORAGE_KEY);
      if (stored) {
        const settings: StoredSettings = JSON.parse(stored);
        if (typeof settings.showBell === 'boolean') {
          setShowBellState(settings.showBell);
        }
      }
    } catch {
      // Storage may be unavailable or malformed.
    }
    setMounted(true);
  }, []);

  const setShowBell = useCallback((value: boolean) => {
    setShowBellState(value);
    const settings: StoredSettings = { showBell: value };
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(settings));
    } catch {
      // Ignore storage write failures (e.g. private browsing quota).
    }
  }, []);

  const contextValue = useMemo<NotificationSettingsContextType>(
    () => ({
      showBell,
      isMounted: mounted,
      setShowBell,
    }),
    [showBell, mounted, setShowBell],
  );

  return (
    <NotificationSettingsContext.Provider value={contextValue}>
      {children}
    </NotificationSettingsContext.Provider>
  );
}

export function useNotificationSettings() {
  const context = useContext(NotificationSettingsContext);
  if (context === undefined) {
    throw new Error(
      'useNotificationSettings must be used within a NotificationSettingsProvider',
    );
  }
  return context;
}
