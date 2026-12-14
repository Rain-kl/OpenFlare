'use client';

import {
  type ReactNode,
  useEffect,
  useMemo,
  useSyncExternalStore,
} from 'react';

export const SENSITIVE_VISIBILITY_STORAGE_KEY = 'openflare-sensitive-revealed';

const listeners = new Set<() => void>();
let fallbackRevealed = false;
let storageBound = false;

function readStoredRevealed(): boolean {
  if (typeof window === 'undefined') {
    return false;
  }
  try {
    const next =
      window.localStorage.getItem(SENSITIVE_VISIBILITY_STORAGE_KEY) === 'true';
    fallbackRevealed = next;
    return next;
  } catch {
    return fallbackRevealed;
  }
}

function getServerSnapshot(): boolean {
  return false;
}

function notifyListeners() {
  for (const listener of listeners) {
    listener();
  }
}

function handleStorageEvent(event: StorageEvent) {
  if (event.key === null || event.key === SENSITIVE_VISIBILITY_STORAGE_KEY) {
    notifyListeners();
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  if (typeof window !== 'undefined' && !storageBound) {
    window.addEventListener('storage', handleStorageEvent);
    storageBound = true;
  }
  return () => {
    listeners.delete(listener);
    if (typeof window !== 'undefined' && storageBound && listeners.size === 0) {
      window.removeEventListener('storage', handleStorageEvent);
      storageBound = false;
    }
  };
}

/**
 * Updates global sensitive field visibility and persists the preference in localStorage.
 */
export function setSensitiveRevealed(revealed: boolean): void {
  fallbackRevealed = revealed;
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.setItem(
        SENSITIVE_VISIBILITY_STORAGE_KEY,
        revealed ? 'true' : 'false',
      );
    } catch {
      // Keep the in-memory state when browser storage is unavailable.
    }
  }
  notifyListeners();
}

/**
 * Toggles global sensitive field visibility between blurred and revealed states.
 */
export function toggleSensitiveRevealed(): boolean {
  const next = !readStoredRevealed();
  setSensitiveRevealed(next);
  return next;
}

/**
 * Subscribes to the global sensitive-data visibility preference (defaults to blurred).
 */
export function useSensitiveVisibility() {
  const revealed = useSyncExternalStore(
    subscribe,
    readStoredRevealed,
    getServerSnapshot,
  );

  return useMemo(
    () => ({
      revealed,
      setRevealed: setSensitiveRevealed,
      toggleRevealed: toggleSensitiveRevealed,
    }),
    [revealed],
  );
}

/**
 * Synchronizes the global sensitive visibility state onto the root document attribute.
 */
export function SensitiveVisibilityProvider({
  children,
}: {
  children: ReactNode;
}) {
  const { revealed } = useSensitiveVisibility();

  useEffect(() => {
    document.documentElement.dataset.sensitiveRevealed = String(revealed);
  }, [revealed]);

  return <>{children}</>;
}
