import { words, type Obj } from "./json";

// Which alerts go to Feishu. Mirrors notify.EffectiveCategories: a default
// category added after the list was saved is on; one the user turned off
// stays off.
export const CATEGORIES = ["infra", "ap_icmp", "ap_controller", "isp_bandwidth", "wan_data", "device_resource", "port_traffic", "network", "new_device"] as const;
// The categories of a list saved without known_categories (notify.LegacyCategories).
const LEGACY = ["infra", "ap_icmp", "ap_controller"];

export function categoriesOn(feishu: Obj): string[] {
  if (!Array.isArray(feishu.categories)) return [...CATEGORIES];
  const known = Array.isArray(feishu.known_categories) ? words(feishu.known_categories) : LEGACY;
  const on = new Set(words(feishu.categories));
  for (const d of CATEGORIES) if (!known.includes(d)) on.add(d);
  return CATEGORIES.filter((c) => on.has(c));
}
