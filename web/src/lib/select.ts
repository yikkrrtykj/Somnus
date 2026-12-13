// UX-14: a comparison selection kept in the URL (?sel) may name targets
// that no longer exist (an old bookmark, a removed target). Only existing
// keys count toward the compare limit; the rest are reported as dropped so
// the view can say so instead of disabling every card.
export function liveSelection(raw: string | null | undefined, existing: Iterable<string>, max: number): { selected: string[]; dropped: number } {
  const have = new Set(existing);
  const keys = [...new Set((raw ?? "").split(",").filter(Boolean))];
  const kept = keys.filter((k) => have.has(k));
  const selected = kept.slice(0, max);
  return { selected, dropped: keys.length - kept.length };
}
