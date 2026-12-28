import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// copyText puts text on the clipboard. A page opened by http://<address> has no
// navigator.clipboard, there the browser copies what is selected.
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Refused: the other way.
  }
  const was = document.activeElement;
  const box = document.createElement("textarea");
  box.value = text;
  box.readOnly = true;
  box.style.cssText = "position:fixed;top:0;opacity:0";
  document.body.append(box);
  box.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    // Not copied.
  }
  box.remove();
  if (was instanceof HTMLElement) was.focus();
  return ok;
}

// goFull fills the display with the page (Safari before 16.4 has its own name
// for it; an iPhone has none and does nothing).
export function goFull(): void {
  const page: HTMLElement & { webkitRequestFullscreen?: () => void } = document.documentElement;
  if (page.requestFullscreen) void page.requestFullscreen().catch(() => undefined);
  else page.webkitRequestFullscreen?.();
}
