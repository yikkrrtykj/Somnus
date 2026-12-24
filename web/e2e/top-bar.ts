import type { Page } from "@playwright/test";

// What is wrong with the top bar as the browser laid it out: a control that
// leaves its row or the window, one that stands higher or lower than its
// neighbours, text that runs out of its control, a row of two lines.
export function topBarFaults(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const out: string[] = [];
    const bar = document.querySelector("header");
    if (!bar) return ["no top bar"];
    for (const [n, row] of [...bar.children].entries()) {
      const parts = [...row.querySelectorAll("button, a, [data-testid=brand], [data-testid=role-badge]")].filter((e) => e.getClientRects().length);
      const seen = parts.map((e) => ({ name: e.getAttribute("data-testid") ?? e.textContent ?? "", e, r: e.getBoundingClientRect() }));
      const middle = seen.map((x) => (x.r.top + x.r.bottom) / 2).sort((a, b) => a - b)[seen.length >> 1] ?? 0;
      for (const { name, e, r } of seen) {
        if (r.right > window.innerWidth + 0.5) out.push(`row ${n + 1} ${name}: ${Math.round(r.right - window.innerWidth)} px out of the window`);
        if (Math.abs((r.top + r.bottom) / 2 - middle) > 1.5) out.push(`row ${n + 1} ${name}: ${((r.top + r.bottom) / 2 - middle).toFixed(1)} px off the line`);
        if (e.scrollWidth > e.clientWidth + 1 && e.clientWidth) out.push(`row ${n + 1} ${name}: text ${e.scrollWidth - e.clientWidth} px wider than its box`);
        for (const o of seen) if (o.e !== e && !o.e.contains(e) && !e.contains(o.e) && o.r.left > r.left && o.r.left < r.right - 0.5 && Math.abs(o.r.top - r.top) < 8) out.push(`row ${n + 1} ${name} lies over ${o.name}`);
      }
      const h = row.getBoundingClientRect().height;
      if (h > 50) out.push(`row ${n + 1}: ${Math.round(h)} px high`);
    }
    return out;
  });
}
