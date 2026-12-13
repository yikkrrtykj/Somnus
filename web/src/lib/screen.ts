// UX-13: the Workspace a fullscreen screen shows. An explicit ?ws wins; a
// bookmarked or typed link without it follows the operator's current
// Workspace (preference), and only then the first one listed. undefined
// while the list (or the preference) is still loading, so the screen never
// flashes another Workspace first.
export function screenWorkspace(
  param: string | null | undefined,
  list: { id: string }[] | undefined,
  stored: string | undefined,
  prefsSettled: boolean,
): string | undefined {
  if (param) return param;
  if (!list || !prefsSettled) return undefined;
  return list.find((w) => w.id === stored)?.id ?? list[0]?.id;
}
