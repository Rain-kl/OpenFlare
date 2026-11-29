'use client';

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

interface BellRingContextType {
  isRinging: boolean;
  triggerRing: () => void;
}

const BellRingContext = createContext<BellRingContextType | undefined>(
  undefined,
);

/**
 * 铃铛响铃动画上下文提供者
 * 用于在 toast 通知时触发顶栏铃铛的响铃动画
 */
export function BellRingProvider({ children }: { children: React.ReactNode }) {
  const [isRinging, setIsRinging] = useState(false);
  const timeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const rafRef = useRef<number | null>(null);

  const clearScheduled = useCallback(() => {
    if (timeoutRef.current !== null) {
      clearTimeout(timeoutRef.current);
      timeoutRef.current = null;
    }
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
  }, []);

  useEffect(() => clearScheduled, [clearScheduled]);

  const triggerRing = useCallback(() => {
    clearScheduled();
    setIsRinging(false);
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = requestAnimationFrame(() => {
        rafRef.current = null;
        setIsRinging(true);
        timeoutRef.current = setTimeout(() => {
          setIsRinging(false);
          timeoutRef.current = null;
        }, 600);
      });
    });
  }, [clearScheduled]);

  const value = useMemo(
    () => ({ isRinging, triggerRing }),
    [isRinging, triggerRing],
  );

  return (
    <BellRingContext.Provider value={value}>
      {children}
    </BellRingContext.Provider>
  );
}

/**
 * 使用铃铛响铃动画的 Hook
 */
export function useBellRing() {
  const context = useContext(BellRingContext);
  if (context === undefined) {
    throw new Error('useBellRing must be used within a BellRingProvider');
  }
  return context;
}
