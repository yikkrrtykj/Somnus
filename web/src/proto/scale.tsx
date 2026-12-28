import { createContext, useContext, useEffect, useState } from "react";

// Fullscreen infra and Ping screens scale with the display (RC.3: their
// text no longer stops growing at 1080p sizes). The factor is the screen's
// size relative to 1920×1080, never below 1 (laptops and phones keep the
// normal size) and at most 2.5. Text and spacing are rem-based, so the
// screen sets the root font size; charts read the factor for their pixel
// heights and fonts.
export const ScaleContext = createContext(1);

export function useScale(): number {
  return useContext(ScaleContext);
}

export function screenScale(width: number, height: number): number {
  const k = Math.min(width / 1920, height / 1080);
  return Math.round(Math.min(2.5, Math.max(1, k)) * 100) / 100;
}

// The pages of the console are read from near by: up to 2560×1440 they keep
// the normal size, and only a 4K display at 100% makes them larger.
export function consoleScale(width: number, height: number): number {
  const k = Math.min(width / 2560, height / 1440);
  return Math.round(Math.min(2, Math.max(1, k)) * 100) / 100;
}

// useScreenScale applies the factor to the document's root font size while
// the screen is mounted (restored on leave) and returns it.
export function useScreenScale(enabled: boolean, of: (width: number, height: number) => number = screenScale): number {
  const [k, setK] = useState(() => (enabled ? of(window.innerWidth, window.innerHeight) : 1));
  useEffect(() => {
    if (!enabled) {
      setK(1);
      return;
    }
    const on = () => setK(of(window.innerWidth, window.innerHeight));
    on();
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, [enabled, of]);
  useEffect(() => {
    if (!enabled) return;
    const root = document.documentElement;
    const before = root.style.fontSize;
    root.style.fontSize = k === 1 ? before : `${16 * k}px`;
    return () => {
      root.style.fontSize = before;
    };
  }, [enabled, k]);
  return k;
}
