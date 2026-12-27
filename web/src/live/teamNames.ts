// RC.4 F: team display names. A name belongs to a stable team number (the
// number in the switch port descriptions, seat identities and history);
// it is display metadata only. Pure functions (tested in
// e2e/team-names.spec.ts); the server validates again (wsconfig
// CheckTeamNames) and is the authority.

export const MAX_TEAM_NAME = 48;

export type NameIssue = "empty" | "too_long" | "control_character" | "formula_prefix" | "surrounding_space";

// The same rules as the server: trimmed, 1..48 characters, no control or
// bidirectional formatting characters, no leading spreadsheet formula
// character.
export function checkTeamName(name: string): NameIssue | null {
  if (name === "") return "empty";
  if (name.trim() !== name) return "surrounding_space";
  if ([...name].length > MAX_TEAM_NAME) return "too_long";
  if (/^[=+\-@]/.test(name)) return "formula_prefix";
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001F\u007F-\u009F‎‏‪-‮⁦-⁩﻿]/.test(name)) return "control_character";
  return null;
}

export interface ImportRow {
  line: number;
  team: number | null;
  name: string;
  error?: "format" | "team_unknown" | "team_duplicate" | NameIssue;
}

// One CSV / pasted line: "number,name" (a Chinese comma as well) or
// "number<TAB>name" (Excel), the name optionally quoted ("a, b" with "" for a quote).
function splitLine(line: string): [string, string] | null {
  const m = /^\s*([^,，\t]*?)\s*[,，\t](.*)$/.exec(line);
  if (!m) return null;
  let name = (m[2] ?? "").trim();
  if (name.length >= 2 && name.startsWith('"') && name.endsWith('"')) name = name.slice(1, -1).replace(/""/g, '"');
  return [m[1] ?? "", name.trim()];
}

// Parses a pasted list or a UTF-8 CSV file against the layout's teams. The
// mapping is by the explicit number only (leading zeros allowed), never by
// position. A first line without a number is taken as a header. Every
// line is reported; the caller writes nothing while any line has an error.
export function parseTeamNames(text: string, teams: readonly number[]): ImportRow[] {
  const valid = new Set(teams);
  const seen = new Map<number, number>();
  const out: ImportRow[] = [];
  const lines = text.replace(/^﻿/, "").split(/\r\n|\n|\r/);
  lines.forEach((raw, i) => {
    if (raw.trim() === "") return;
    const cells = splitLine(raw);
    const num = cells ? /^0*(\d{1,3})$/.exec(cells[0]) : null;
    if (!cells || !num) {
      if (i === 0 && out.length === 0 && cells) return; // header
      out.push({ line: i + 1, team: null, name: raw.trim(), error: "format" });
      return;
    }
    const team = Number(num[1]);
    const name = cells[1];
    const row: ImportRow = { line: i + 1, team, name };
    if (!valid.has(team)) row.error = "team_unknown";
    else if (seen.has(team)) row.error = "team_duplicate";
    else {
      const issue = checkTeamName(name);
      if (issue) row.error = issue;
    }
    seen.set(team, i + 1);
    out.push(row);
  });
  return out;
}

// The names to store: the current map with the imported rows applied (teams
// not in the import keep their names). Only for an import without errors.
export function mergeTeamNames(current: Readonly<Record<string, string>>, rows: readonly ImportRow[]): Record<string, string> {
  const next: Record<string, string> = { ...current };
  for (const r of rows) if (r.team !== null && !r.error) next[String(r.team)] = r.name;
  return next;
}
