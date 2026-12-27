import { expect, test } from "@playwright/test";
import { MAX_TEAM_NAME, checkTeamName, mergeTeamNames, parseTeamNames } from "../src/live/teamNames";

// RC.4 F5: the bulk import of team names. Pure rules, no browser.
const TEAMS = Array.from({ length: 16 }, (_, i) => i + 1);

test("import: numbers map explicitly (leading zeros), Excel tabs, CSV quotes, header", () => {
  const rows = parseTeamNames('﻿编号,名称\n01,雷霆\n14\tΩmega 🐉\n3,"Alpha, Bravo ""A"""\r\n\n', TEAMS);
  expect(rows.map((r) => [r.team, r.name, r.error ?? null])).toEqual([
    [1, "雷霆", null],
    [14, "Ωmega 🐉", null],
    [3, 'Alpha, Bravo "A"', null],
  ]);
  // The comma of a Chinese keyboard, and only the first one parts.
  expect(parseTeamNames("1，雷霆\n 02 ， 猎鹰，二队\n3,甲，乙", TEAMS).map((r) => [r.team, r.name, r.error ?? null])).toEqual([
    [1, "雷霆", null],
    [2, "猎鹰，二队", null],
    [3, "甲，乙", null],
  ]);
});

test("import: every error is reported per line, nothing is merged from an erroneous import", () => {
  const rows = parseTeamNames(["2,ok", "17,out of range", "2,dup", "x,bad", "5,", "6,=HYPERLINK(1)", `7,${"长".repeat(MAX_TEAM_NAME + 1)}`, "8,a‮b", "nocomma"].join("\n"), TEAMS);
  expect(rows.map((r) => r.error ?? null)).toEqual([null, "team_unknown", "team_duplicate", "format", "empty", "formula_prefix", "too_long", "control_character", "format"]);
  // the layout decides the valid numbers, never the screen position
  expect(parseTeamNames("3,x", [1, 2])[0]?.error).toBe("team_unknown");
});

test("merge: names not in the import are kept; only valid rows apply", () => {
  const rows = parseTeamNames("1,新名\n2,=bad", TEAMS);
  expect(mergeTeamNames({ "1": "旧", "9": "保留" }, rows)).toEqual({ "1": "新名", "9": "保留" });
});

test("name rules match the server", () => {
  expect(checkTeamName("Team A")).toBeNull();
  expect(checkTeamName(" A")).toBe("surrounding_space");
  expect(checkTeamName("@x")).toBe("formula_prefix");
  expect(checkTeamName("a\tb")).toBe("control_character");
  expect(checkTeamName("长".repeat(MAX_TEAM_NAME))).toBeNull();
});
