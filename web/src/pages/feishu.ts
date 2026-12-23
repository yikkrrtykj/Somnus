import { words, type Obj } from "./json";

// Which alerts go to Feishu. Mirrors notify.EffectiveCategories: a default
// category added after the list was saved is on; one the user turned off
// stays off.
export const CATEGORIES = ["infra", "ap_icmp", "ap_controller", "isp_bandwidth", "wan_data", "device_resource", "network", "new_device", "player_ping"] as const;
// Everything except player Ping (notify.DefaultCategories).
const DEFAULTS: readonly string[] = CATEGORIES.filter((c) => c !== "player_ping");
// The categories of a list saved without known_categories (notify.LegacyCategories).
const LEGACY = ["infra", "player_ping", "ap_icmp", "ap_controller"];

export function categoriesOn(feishu: Obj): string[] {
  if (!Array.isArray(feishu.categories)) return [...DEFAULTS];
  const known = Array.isArray(feishu.known_categories) ? words(feishu.known_categories) : LEGACY;
  const on = new Set(words(feishu.categories));
  for (const d of DEFAULTS) if (!known.includes(d)) on.add(d);
  return CATEGORIES.filter((c) => on.has(c));
}
