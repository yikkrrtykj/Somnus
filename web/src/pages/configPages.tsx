import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery } from "@tanstack/react-query";
import { KeyRound } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { FeishuNotice, FeishuTest } from "@/components/FeishuSending";
import { ApiError, api, type Workspace } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import { useDHCPActions } from "@/live/diagnostics";
import { AP_GROUP, lineInterface } from "@/live/infra";
import type { InfraView, PingResult, PingView, WanInterface } from "@/live/infra";
import { LAYOUTS, teamName } from "@/live/layouts";
import { domainView, useLive, useNow } from "@/live/live";
import { mergeTeamNames, parseTeamNames } from "@/live/teamNames";
import { TimeProvider } from "@/proto/time";
import { StagePreview as ScreenPreview } from "@/proto/views/Bigscreen";
import { NEW_UNITS, cores, followCore, linesWithoutBandwidth, secretSet, setFirewall, setStage, setTunnelRows, setVLANs, stageOf, tunnelRows, withPlayers } from "./configModel";
import { WAN_KEYWORDS, communityState, follow, foundLines, hideFound, isAddress, lineRows, linesBefore, listedSwitches, moreFirewalls, serverRows, setFirewallVIP, setLineRows, setLineSearch, setMoreFirewalls, setServerRows, setSwitches, showFound, span, splitAddresses, switchEntries, type SwitchRole } from "./devices";
import { CATEGORIES, categoriesOn } from "./feishu";
import { Bad, Box, Check, CheckAt, Field, Fold, ListAt, Pick, PickAt, Row, Rows, Sec, SecretBox, TextAt, Was, WasAt, button, useForm } from "./form";
import { arr, getAt, isObj, same, setAt, str, words, type Obj } from "./json";

// The five configuration pages. Every device is typed in once, on the page
// where one would look for it; the rest follows from it (devices.ts,
// configModel.ts and the server's derive.go).

interface Seen {
  address: string;
  name: string;
  silent: boolean;
}

function Devices({ devices }: { devices: Seen[] }) {
  const { t } = useTranslation();
  return (
    <ul className="grid max-w-3xl gap-x-8 gap-y-0.5 text-sm md:grid-cols-2">
      {devices.map((d) => (
        <li key={d.address} className="flex min-w-0 items-baseline gap-3" data-testid={`sw-${d.address}`} data-silent={d.silent}>
          <span className="w-36 truncate text-slate-100" title={d.name}>
            {d.name || d.address}
          </span>
          {d.name ? <span className="tabular-nums text-slate-400">{d.address}</span> : null}
          {d.silent ? <span className="whitespace-nowrap font-semibold text-state-critical">{t("config.sw.silent")}</span> : null}
        </li>
      ))}
    </ul>
  );
}

// ---- Event and players -----------------------------------------------------

const COLUMNS: Record<number, string> = { 2: "sm:grid-cols-2", 3: "sm:grid-cols-3", 4: "sm:grid-cols-4", 6: "sm:grid-cols-6", 8: "sm:grid-cols-4 xl:grid-cols-8" };
const ZONES = ["Asia/Shanghai", "Asia/Hong_Kong", "Asia/Taipei", "Asia/Tokyo", "Asia/Seoul", "Asia/Singapore", "Asia/Bangkok", "Asia/Dubai", "Europe/London", "Europe/Paris", "Europe/Berlin", "America/New_York", "America/Chicago", "America/Los_Angeles", "America/Sao_Paulo", "Australia/Sydney", "UTC"];

export function EventPage() {
  const { t } = useTranslation();
  const { body, applied, patch, ws } = useForm();
  const admin = roleFor(useSession().data, ws) === "admin";
  const workspaces = useQuery({ queryKey: ["workspaces"], queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/workspaces", undefined, signal) });
  const name = getAt(body, ["basics", "event_name"]);
  // The screens show the name of the Workspace; a new one is given to it
  // when it is applied.
  const edited = name !== getAt(applied, ["basics", "event_name"]);
  const running = workspaces.data?.find((w) => w.id === ws)?.name ?? str(getAt(applied, ["basics", "event_name"]));
  const zone = str(getAt(body, ["basics", "timezone"]));
  const stage = stageOf(body);
  const players = getAt(body, ["monitor", "players", "enabled"]) === true;
  return (
    <>
      <Sec title={t("config.sec.event")} testId="cfg-sec-event">
        <Row>
          <Field id="event_name" label={t("config.field.eventName")} w="sm:w-72" after={edited ? <Was text={t("config.was", { value: running })} onUndo={() => patch(["basics", "event_name"], getAt(applied, ["basics", "event_name"]))} /> : null}>
            <Box id="event_name" value={edited ? str(name) : running} disabled={!admin} onChange={(v) => patch(["basics", "event_name"], v)} />
            {admin ? null : <span className="block pt-1 text-xs text-slate-400">{t("config.adminOnly")}</span>}
          </Field>
          <PickAt
            id="language"
            path={["bigscreen", "language"]}
            label={t("config.field.screenLanguage")}
            w="sm:w-32"
            half
            options={[
              ["zh-CN", "中文"],
              ["en-US", "English"],
            ]}
          />
          <PickAt id="timezone" path={["basics", "timezone"]} label={t("config.field.timezone")} w="sm:w-48" options={[["", t("config.zoneDefault")], ...[...new Set([...(zone ? [zone] : []), ...ZONES])].filter((z) => z !== "Asia/Shanghai" || z === zone).map((z): [string, string] => [z, z])]} />
        </Row>
      </Sec>
      <StagePart />
      <Sec title={t("config.sec.players")} note={t("config.playersNote")} testId="cfg-sec-players">
        <PlayersCheck on={players} />
        {players ? (
          <Row>
            <TextAt id="grace" path={["monitor", "players", "offline_grace_seconds"]} label={t("config.field.grace")} w="sm:w-40" half range={[0, 3600]} placeholder={"300"} />
          </Row>
        ) : null}
      </Sec>
      {stage.layout ? <StagePreview /> : null}
    </>
  );
}

function PlayersCheck({ on }: { on: boolean }) {
  const { t } = useTranslation();
  const { body, set } = useForm();
  return (
    <Check id="players" checked={on} onChange={(v) => set(withPlayers(body, { enabled: v }))}>
      {t("config.field.playersOn")}
    </Check>
  );
}

function StagePart() {
  const { t } = useTranslation();
  const { body, applied, set, patch } = useForm();
  const { layout, rows, size } = stageOf(body);
  const was = stageOf(applied);
  const saved = getAt(body, ["bigscreen", "team_names"]);
  const names = (isObj(saved) ? saved : {}) as Record<string, string>;
  const [held, setHeld] = useState<number | null>(null);
  const [paste, setPaste] = useState<string | null>(null);
  const setNames = (next: Record<string, string>) => patch(["bigscreen", "team_names"], Object.keys(next).length ? next : undefined);
  const rename = (n: number, v: string) => {
    const next = { ...names };
    if (v) next[String(n)] = v;
    else delete next[String(n)];
    setNames(next);
  };
  const swap = (a: number, b: number) => {
    setHeld(null);
    if (!layout || a === b) return;
    set(setStage(body, layout.id, rows.map((r) => r.map((x) => (x === a ? b : x === b ? a : x))), size));
  };
  const parsed = paste === null || !layout ? [] : parseTeamNames(paste, layout.groups.flat());
  const wrong = parsed.filter((r) => r.error);
  return (
    <Sec title={t("config.sec.layout")} testId="cfg-sec-layout">
      <Row>
        <Field id="layout" label={t("config.field.layout")} w="sm:w-72" after={<WasAt path={["bigscreen", "layout"]} show={(v) => (str(v) ? t(`proto.layouts.${str(v)}` as "proto.layouts.match-5v5") : "")} undo={() => set(setStage(body, was.layout?.id ?? "", was.rows, was.size))} />}>
          <Pick
            id="layout"
            value={layout?.id ?? ""}
            onChange={(id) => id && set(setStage(body, id, null, 0))}
            options={[...(layout ? [] : [["", t("config.notChosen")] as [string, string]]), ...LAYOUTS.map((l): [string, string] => [l.id, t(`proto.layouts.${l.id}` as "proto.layouts.match-5v5")])]}
          />
        </Field>
        {layout && layout.teamSizes.length > 1 ? (
          <Field id="size" label={t("config.field.teamSize")} w="sm:w-32" half after={was.layout?.id === layout.id && was.size !== size ? <Was text={t("config.was", { value: t("config.players", { n: was.size }) })} onUndo={() => set(setStage(body, layout.id, rows, was.size))} /> : null}>
            <Pick id="size" value={String(size)} onChange={(v) => set(setStage(body, layout.id, rows, Number(v)))} options={layout.teamSizes.map((n): [string, string] => [String(n), t("config.players", { n })])} />
          </Field>
        ) : null}
      </Row>
      {layout
        ? rows.map((row, ri) => (
            <div key={ri} data-testid={`cfg-order-${ri}`} data-order={row.join(",")}>
              {rows.length > 1 ? <p className="pb-1 text-sm text-slate-300">{t("config.rowN", { n: ri + 1 })}</p> : null}
              <div className={cn("grid max-w-5xl grid-cols-2 gap-2", COLUMNS[row.length] ?? "sm:grid-cols-4")}>
                {row.map((n) => (
                  <div key={n} id={`f-team.${n}`} className="min-w-0" onDragOver={(e) => e.preventDefault()} onDrop={(e) => {
                    e.preventDefault();
                    if (held !== null) swap(held, n);
                  }}>
                    <button
                      type="button"
                      draggable
                      className={cn("mb-1 cursor-grab rounded px-1 text-xs", held === n ? "bg-sky-600 text-white" : "text-slate-400 hover:bg-bg-2")}
                      onDragStart={(e) => {
                        e.dataTransfer.setData("text/plain", String(n));
                        setHeld(n);
                      }}
                      onDragEnd={() => setHeld(null)}
                      onClick={() => (held === null ? setHeld(n) : swap(held, n))}
                      aria-pressed={held === n}
                      data-testid={`cfg-team-${n}`}
                    >
                      {t("config.teamN", { n })}
                    </button>
                    <Box id={`team.${n}`} value={str(names[String(n)])} placeholder={teamName(n)} label={t("config.teamN", { n })} onChange={(v) => rename(n, v)} />
                    <Bad id={`team.${n}`} />
                    <WasAt path={["bigscreen", "team_names", String(n)]} undo={() => rename(n, str(getAt(applied, ["bigscreen", "team_names", String(n)])))} />
                  </div>
                ))}
              </div>
            </div>
          ))
        : null}
      {layout ? (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-slate-400">
          <span>{held === null ? t("config.swapHint") : t("config.swapHeld", { n: held })}</span>
          <button type="button" className="text-sm text-sky-300 hover:underline" onClick={() => setPaste(paste === null ? "" : null)} data-testid="cfg-paste">
            {t("config.pasteNames")}
          </button>
          {same(rows, layout.groups) ? null : (
            <button type="button" className="text-sm text-sky-300 hover:underline" onClick={() => set(setStage(body, layout.id, null, size))} data-testid="cfg-order-reset">
              {t("config.orderReset")}
            </button>
          )}
        </div>
      ) : null}
      {paste === null ? null : (
        <div className="max-w-md space-y-2">
          <p className="text-xs text-slate-400">{t("config.pasteHint")}</p>
          <textarea className="w-full rounded border border-bg-3 bg-bg-0 px-2 py-1 text-sm text-slate-100" rows={6} value={paste} placeholder={t("config.pasteExample")} onChange={(e) => setPaste(e.target.value)} data-testid="cfg-paste-text" />
          {wrong.map((r) => (
            <p key={r.line} className="text-xs text-state-critical" data-testid={`cfg-paste-bad-${r.line}`}>
              {t("config.pasteLine", { n: r.line })}: {t(`config.nameBad.${r.error ?? "format"}` as "config.nameBad.format")}
            </p>
          ))}
          <div className="flex flex-wrap items-center gap-3">
            <button
              type="button"
              className={button}
              disabled={!parsed.length || wrong.length > 0}
              onClick={() => {
                setNames(mergeTeamNames(names, parsed));
                setPaste(null);
              }}
              data-testid="cfg-paste-fill"
            >
              {t("config.pasteFill", { n: parsed.length })}
            </button>
            <label className="cursor-pointer text-sm text-sky-300 hover:underline">
              {t("config.pasteFile")}
              <input
                type="file"
                accept=".csv,text/csv,text/plain"
                className="sr-only"
                onChange={(e) => {
                  const f = e.target.files?.[0];
                  e.target.value = "";
                  if (f && f.size <= 64 * 1024) void f.text().then(setPaste);
                }}
                data-testid="cfg-paste-file"
              />
            </label>
          </div>
        </div>
      )}
    </Sec>
  );
}

// What the screen shows once this is applied; drawn only while it is open.
function StagePreview() {
  const { t } = useTranslation();
  const { body } = useForm();
  const [open, setOpen] = useState(false);
  const { layout, rows, size } = stageOf(body);
  const names = getAt(body, ["bigscreen", "team_names"]);
  return (
    <details className="border-t border-bg-3 py-4" onToggle={(e) => setOpen(e.currentTarget.open)} data-testid="cfg-preview">
      <summary className="w-fit cursor-pointer text-sm text-slate-300">{t("config.preview")}</summary>
      {open && layout ? (
        <div className="mt-3">
          <TimeProvider locked>
            <ScreenPreview stage={{ layoutId: layout.id, groups: rows, teamNames: (isObj(names) ? names : {}) as Record<string, string>, teamSize: size }} />
          </TimeProvider>
        </div>
      ) : null}
    </details>
  );
}

// ---- WAN and firewall ------------------------------------------------------

// The firewall is read with the community of the switches; one of its own is
// set in the whole body.
function Community({ id }: { id: string }) {
  const { t } = useTranslation();
  const { body, secrets, setSecret } = useForm();
  const state = communityState(body, "switch");
  return (
    <>
      <Box id={id} type="password" value={secrets.snmp ?? ""} placeholder={state === "set" ? t("config.keep") : undefined} onChange={(v) => setSecret("snmp", v)} />
      {state === "env" ? <span className="block pt-1 text-xs text-slate-400">{t("config.communityEnv")}</span> : null}
    </>
  );
}

const MBPS: [number, number] = [1, 1000000];

// What was read for one line: its interface, address and gateway, or why
// there is none.
function LineRead({ line, interfaces, chosen, auto }: { line: string; interfaces: WanInterface[]; chosen: string; auto?: boolean }) {
  const { t } = useTranslation();
  const { ws, applied } = useForm();
  const live = useLive(ws);
  const now = useNow();
  const cell = "block py-1.5 text-sm";
  if (auto)
    return (
      <span className={cn(cell, "tabular-nums text-slate-300")} data-testid="cfg-line-auto">
        {interfaces.find((i) => i.name === chosen)?.address || t("config.lineNoIp")}
        <span className="block text-xs text-slate-400">{t("config.lineAuto")}</span>
      </span>
    );
  const l = (domainView<InfraView>(live, "infra", now).body?.snapshot.wan.lines ?? []).find((x) => x.name.toLowerCase() === line.trim().toLowerCase());
  const was = lineRows(applied).find((x) => str(x.name) === line);
  if (!l || !was || str(was.interface) !== chosen) return <span className={cn(cell, "text-slate-500")}>—</span>;
  // An interface that is there is found with the next evaluation.
  const label = (chosen || line).trim().toLowerCase();
  if (l.state === "unbound" && interfaces.some((i) => i.name.toLowerCase() === label || i.alias?.toLowerCase() === label))
    return <span className={cn(cell, "text-slate-500")}>{t("config.lineReading")}</span>;
  if (l.state === "unbound")
    return interfaces.length ? (
      <span className={cn(cell, "text-state-degraded")} data-testid="cfg-line-unbound">
        {t("config.lineNotFound")}
      </span>
    ) : (
      <span className={cn(cell, "text-slate-500")}>—</span>
    );
  return (
    <span className={cn(cell, "tabular-nums text-slate-300")} data-testid="cfg-line-read">
      {l.wan_ip || t("config.lineNoIp")}
      {l.gateway ? ` · ${t("config.lineGateway", { ip: l.gateway })}` : ""}
    </span>
  );
}

export function WanPage() {
  const { t } = useTranslation();
  const { ws, body, applied, set } = useForm();
  const fw = getAt(body, ["infra", "firewall"]);
  const f: Obj = isObj(fw) ? fw : {};
  const vip = str(f.vip);
  // A new firewall is a pair; what is chosen before anything is filled in is
  // kept here, since an empty firewall is none.
  const [picked, setPicked] = useState("active_standby");
  const mode = isObj(fw) ? str(f.ha_mode) || "none" : picked;
  const units = isObj(fw) ? arr(f.units) : mode === "none" ? [] : NEW_UNITS;
  const as = isObj(fw) ? {} : { ha_mode: mode };
  // The entries that an older configuration holds for a firewall or line
  // follow it.
  const change = (next: Obj) => set(follow(body, next));
  const lines = lineRows(body);
  const setLines = (rows: Obj[]) => set(setLineRows(body, rows));
  const running = linesBefore(applied, body);
  const others = arr(getAt(body, ["infra", "isp", "capacity"])).findIndex((c) => c.isp === "*");
  const quiet = linesWithoutBandwidth(body);
  const unlimited = quiet.names.length ? t("config.noBandwidth", { names: quiet.names.join(t("config.listSep")) }) : quiet.found ? t("config.noBandwidthFound") : "";
  const tunnels = tunnelRows(body);
  const names = [...new Set([...lines.map((l) => str(l.name)), ...tunnels.map((r) => str(r.configured_isp))])].filter(Boolean);
  const elsewhere = tunnels.some((r) => str(r.target) && r.target !== vip);
  // The interfaces the firewalls reported, to choose from.
  const live = useLive(ws);
  const snapshot = domainView<InfraView>(live, "infra", useNow()).body?.snapshot;
  const found = (snapshot?.discovery ?? []).flatMap((d) => d.interfaces ?? []);
  const savedVIP = str(getAt(applied, ["infra", "firewall", "vip"]));
  const savedVip = savedVIP === vip;
  const listed = found.map((x): [string, string] => [x.name, [x.name, x.alias].filter(Boolean).join(" · ")]);
  // The interfaces of the firewall that are lines by their description and not
  // written down yet follow the lines. They are no part of the configuration
  // until something is filled in, and one that was removed stays away.
  const on = new Map((snapshot?.wan.lines ?? []).map((l): [string, string | undefined] => [l.name.toLowerCase(), lineInterface(l, snapshot?.discovery)]));
  const autos = foundLines(body, found, on);
  const offered = useRef(new Map<string, string>());
  for (const a of autos) offered.current.set(str(a.interface), str(a.name));
  const shown = [...lines, ...autos];
  // The source of the bandwidth comes with the first number and is not typed.
  const untouched = (r: Obj) => offered.current.get(str(r.interface)) === str(r.name) && Object.keys(r).every((k) => ["name", "interface", "source"].includes(k) || r[k] === undefined);
  const setShown = (rows: Obj[]) => {
    const kept = rows.filter((r) => !autos.includes(r) && !(untouched(r) && !lineRows(applied).some((x) => x.name === r.name)));
    const next = setLineRows(body, kept);
    const again = rows.length < shown.length ? foundLines(next, found, on).filter((a) => !rows.some((r) => r.interface === a.interface)) : [];
    const back = rows.length > shown.length ? rows.filter((r) => !shown.includes(r)).flatMap((r) => [str(r.interface), on.get(str(r.name).toLowerCase()) ?? ""]) : [];
    set(showFound(hideFound(next, again.map((a) => str(a.interface))), back, applied));
  };
  const missing = lines.map((l) => str(l.interface)).filter((x) => x && !found.some((f) => f.name === x));
  const choices: [string, string][] = [["", t("config.lineIfAuto")], ...listed, ...[...new Set(missing)].map((x): [string, string] => [x, x])];
  return (
    <>
      <Sec title={t("config.sec.firewall")} testId="cfg-sec-firewall">
        <Row>
          <Field id="fw.name" label={t("config.field.name")} after={<WasAt path={["infra", "firewall", "name"]} />}>
            <Box id="fw.name" value={str(f.name)} onChange={(v) => change(setFirewall(body, { ...as, name: v }))} />
          </Field>
          <Field id="fw.vip" label={t("config.fwAddress")} after={<WasAt path={["infra", "firewall", "vip"]} undo={() => set(setFirewall(setFirewallVIP(body, savedVIP), as))} />}>
            <Box id="fw.vip" value={vip} onChange={(v) => set(setFirewall(setFirewallVIP(body, v.trim()), as))} />
          </Field>
          <Field id="fw.mode" label={t("config.field.haMode")} w="sm:w-32" half after={<WasAt path={["infra", "firewall", "ha_mode"]} show={(v) => (str(v) ? t(`config.haMode.${str(v)}` as "config.haMode.none") : "")} undo={() => change(setFirewall(body, { ha_mode: getAt(applied, ["infra", "firewall", "ha_mode"]), units: getAt(applied, ["infra", "firewall", "units"]) }))} />}>
            <Pick
              id="fw.mode"
              value={mode}
              onChange={(v) => {
                setPicked(v);
                if (isObj(fw)) change(setFirewall(body, { ha_mode: v }));
              }}
              options={(["none", "active_standby", "active_active"] as const).map((k) => [k, t(`config.haMode.${k}`)])}
            />
          </Field>
        </Row>
        {communityState(body, "firewall") !== "same" ? (
          <p className="text-xs text-slate-400" data-testid="cfg-fw-community">
            {t("config.communityOwn")}
          </p>
        ) : null}
        {mode !== "none" || units.length ? (
          <div id="f-units">
            <Rows
              id="unit"
              rows={units}
              was={arr(getAt(applied, ["infra", "firewall", "units"]))}
              onChange={(rows) => change(setFirewall(body, { ...as, units: rows }))}
              columns={[
                { key: "name", label: t("config.field.unit"), w: "sm:w-44", placeholder: "FW-A" },
                { key: "address", label: t("config.field.unitAddress"), w: "sm:w-44" },
              ]}
              add={units.length < 2 ? t("config.addUnit") : undefined}
              fresh={() => ({ name: "", address: "" })}
            />
            <Bad id="units" />
          </div>
        ) : null}
      </Sec>
      <Sec title={t("config.sec.moreFirewalls")} testId="cfg-sec-moreFirewalls">
        <Rows
          id="fwm"
          rows={moreFirewalls(body)}
          was={moreFirewalls(applied)}
          onChange={(rows) => set(setMoreFirewalls(body, rows))}
          columns={[
            { key: "name", label: t("config.field.name"), w: "sm:w-44", placeholder: "FW-2" },
            { key: "address", label: t("config.field.address"), w: "sm:w-44" },
          ]}
          add={t("config.addFirewall")}
          fresh={() => ({ name: "", address: "" })}
        />
      </Sec>
      <Sec title={t("config.sec.lines")} testId="cfg-sec-lines">
        {lines.length && !vip ? (
          <p className="text-sm text-state-degraded" data-testid="cfg-lines-no-firewall">
            {t("config.linesNoFirewall")}
          </p>
        ) : null}
        {vip && !found.length ? (
          <p className="text-sm text-state-degraded" data-testid="cfg-lines-unread">
            {t(savedVip ? "config.firewallUnread" : "config.firewallUnsaved")}
          </p>
        ) : null}
        <Rows
          id="line"
          rows={shown}
          was={[...running, ...autos]}
          onChange={setShown}
          rowKey={(r, i) => (offered.current.has(str(r.interface)) && shown.findIndex((x) => x.interface === r.interface) === i ? `if:${str(r.interface)}` : i)}
          columns={[
            { key: "name", label: t("config.field.line"), w: "sm:w-32 xl:w-36 2xl:w-40", placeholder: "telecom-1" },
            { key: "down_mbps", label: t("config.field.down_mbps"), w: "sm:w-20 2xl:w-24", range: MBPS },
            { key: "up_mbps", label: t("config.field.up_mbps"), w: "sm:w-20 2xl:w-24", range: MBPS },
            { key: "interface", label: t("config.field.lineIf"), w: "sm:w-44 xl:w-52 2xl:w-60", options: found.length ? choices : undefined, placeholder: t("config.lineIfAuto") },
            { key: "read", label: t("config.field.lineRead"), w: "sm:w-40 xl:w-60 2xl:w-72", cell: (r) => <LineRead line={str(r.name)} interfaces={found} chosen={str(r.interface)} auto={autos.includes(r)} /> },
          ]}
          add={t("config.addLine")}
          fresh={() => ({ name: "" })}
        />
        {unlimited ? (
          <p className="text-sm text-state-degraded" data-testid="cfg-lines-no-bandwidth">
            {unlimited}
          </p>
        ) : null}
        {others >= 0 ? (
          <Row>
            <TextAt id="others.down" path={["infra", "isp", "capacity", others, "down_mbps"]} label={t("config.othersDown")} half range={MBPS} />
            <TextAt id="others.up" path={["infra", "isp", "capacity", others, "up_mbps"]} label={t("config.othersUp")} half range={MBPS} />
          </Row>
        ) : null}
        <Fold title={t("config.linesFold")} open={lines.some((l) => !!l.metric_ifindex)} testId="cfg-lines-fold">
          <Check id="lineSearch" checked={getAt(body, ["infra", "isp", "auto_discovery"]) !== false} onChange={(on) => set(setLineSearch(body, on))}>
            {t("config.field.lineSearch")}
          </Check>
          <Row>
            <ListAt id="keywords" path={["infra", "isp", "wan_keywords"]} label={t("config.keywordsLabel")} w="sm:w-96" placeholder={WAN_KEYWORDS.join(", ")} />
          </Row>
          {lines.length ? (
            <Rows
              id="line"
              rows={lines}
              was={running}
              onChange={setLines}
              columns={[
                { key: "line", label: t("config.field.line"), w: "sm:w-40", cell: (r) => <span className="block truncate py-1.5 text-sm text-slate-300">{str(r.name) || "—"}</span> },
                { key: "wan_ip", label: t("config.field.wanIp"), w: "sm:w-40" },
                { key: "gateway", label: t("config.field.gateway"), w: "sm:w-40" },
                { key: "metric_target", label: t("config.field.metricTarget"), w: "sm:w-40", placeholder: vip },
                { key: "metric_ifindex", label: t("config.field.ifIndex"), w: "sm:w-28", range: [1, 2147483647] },
              ]}
            />
          ) : null}
        </Fold>
      </Sec>
      <Sec title={t("config.sec.remoteOb")} testId="cfg-sec-remoteOb">
        {tunnels.length || getAt(body, ["remote_ob", "enabled"]) === true ? (
          <CheckAt id="remote_ob" path={["remote_ob", "enabled"]}>
            {t("config.field.remoteObOn")}
          </CheckAt>
        ) : null}
        <Rows
          id="tunnel"
          rows={tunnels}
          was={tunnelRows(applied)}
          onChange={(rows) => set(setTunnelRows(body, rows))}
          columns={[
            { key: "name", label: t("config.field.name"), w: "sm:w-40" },
            { key: "interface", label: t("config.field.tunnelIf"), w: "sm:w-32", placeholder: "tunnel.1" },
            { key: "configured_isp", label: t("config.field.egress"), w: "sm:w-40", options: [["", t("config.notChosen")], ...names.map((n): [string, string] => [n, n])] },
            { key: "peer", label: t("config.field.peer"), w: "sm:w-40" },
            ...(elsewhere ? [{ key: "target", label: t("config.field.tunnelDevice"), w: "sm:w-36" }] : []),
          ]}
          add={t("config.addTunnel")}
          fresh={() => ({ name: "", interface: "", target: vip })}
        />
      </Sec>
    </>
  );
}

// ---- Switches and servers --------------------------------------------------

// How many lines a list of addresses takes: none is broken over two.
const linesOf = (text: string, wide: number) =>
  text.split("\n").reduce((n, line) => {
    let at = 0;
    for (const word of line.split(" ")) {
      if (at && at + word.length > wide) [n, at] = [n + 1, 0];
      at += word.length + 1;
    }
    return n + 1;
  }, 0);

// SwitchPart is the box of one kind of switch, with what was found of it.
// While it is typed in, every keystroke is applied to the body as it was
// before the first one: a half typed address that is another switch's never
// moves that switch.
function SwitchPart({ role, seen, head }: { role: SwitchRole; seen: Seen[]; head: string }) {
  const { t } = useTranslation();
  const { body, applied, set, bad } = useForm();
  const [edit, setEdit] = useState<{ from: Obj; text: string } | null>(null);
  const old = switchEntries(applied, role);
  const text = edit ? edit.text : switchEntries(body, role).join(", ");
  return (
    <Sec title={t(`config.sec.${role}`)} testId={`cfg-sec-${role}`}>
      <div className="grid gap-x-8 gap-y-2 md:grid-cols-[14rem_minmax(0,1fr)]">
        <div className="min-w-0">
        <label id={`f-sw.${role}`} className="block min-w-0 scroll-mt-24">
          <textarea
            className={cn("block w-full resize-y rounded border bg-bg-0 px-2 py-1 text-sm leading-[1.375rem] tabular-nums text-slate-100 placeholder:text-slate-500", bad.has(`sw.${role}`) ? "border-state-critical" : "border-bg-3")}
            rows={Math.min(12, linesOf(text, 24))}
            value={text}
            placeholder={role === "core" ? "10.0.0.1" : role === "stage" ? "10.0.0.31-34" : "10.0.0.11-30"}
            spellCheck={false}
            aria-label={t(`config.sec.${role}`)}
            aria-invalid={bad.has(`sw.${role}`)}
            onChange={(e) => {
              const from = edit?.from ?? body;
              setEdit({ from, text: e.target.value });
              const next = setSwitches(from, role, splitAddresses(e.target.value));
              set(role === "core" ? followCore(cores(from), next) : next);
            }}
            onBlur={() => setEdit(null)}
            data-testid={`cfg-sw.${role}`}
          />
          <Bad id={`sw.${role}`} />
        </label>
          {!edit && !same([...old].sort(), [...switchEntries(body, role)].sort()) ? <Was text={t("config.was", { value: old.join(", ") || t("config.wasEmpty") })} onUndo={() => set(setSwitches(body, role, old))} /> : null}
        </div>
        <div className="min-w-0">
          {head ? (
            <p className="pb-1 text-sm text-slate-300" data-testid={`cfg-sw.${role}.head`}>
              {head}
            </p>
          ) : null}
          <Devices devices={seen} />
        </div>
      </div>
    </Sec>
  );
}

// CoreBox: which device; the core switches are offered, any other address can
// be typed.
function CoreBox({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation();
  const { body } = useForm();
  const list = cores(body);
  const [other, setOther] = useState(false);
  const typed = other || (value !== "" && !list.includes(value));
  return (
    <span className="block space-y-1">
      <Pick
        id={id}
        value={typed ? "*" : value}
        onChange={(v) => {
          setOther(v === "*");
          onChange(v === "*" ? "" : v);
        }}
        options={[...(value === "" && !typed ? [["", t("config.notChosen")] as [string, string]] : []), ...list.map((a): [string, string] => [a, t("config.coreAt", { ip: a })]), ["*", t("config.otherDevice")]]}
      />
      {typed ? <Box id={id} value={value} placeholder={"IP"} onChange={(v) => onChange(v.trim())} testId={`cfg-${id}.other`} /> : null}
    </span>
  );
}

export function SwitchPage() {
  const { t } = useTranslation();
  const { ws, body, applied, set, found } = useForm();
  const now = useNow();
  const pings = domainView<PingView>(useLive(ws), "ping", now).body?.targets ?? [];
  // The names and states are those of the applied configuration.
  const listed = listedSwitches(applied);
  const seen = (role: SwitchRole): Seen[] => {
    const out = new Map<string, Seen>();
    const add = (address: string, name: string, silent: boolean) => {
      const ping = pings.find((x) => x.address === address && (x.group === "core" || x.group === "stage" || x.group === "distribution"));
      out.set(address, { address, name: name || (ping && ping.name !== address ? ping.name : ""), silent: ping ? ping.state === "down" : silent });
    };
    for (const [a, r] of listed) if (r === role && isAddress(a)) add(a, "", false);
    if (role !== "core") for (const x of found?.switches ?? []) if (x.role === role && !listed.has(x.address)) add(x.address, x.name, !!found?.last_sweep_at && !x.answering);
    return [...out.values()].sort((a, b) => (span(a.address)?.[0] ?? 0) - (span(b.address)?.[0] ?? 0));
  };
  const part = (role: SwitchRole) => {
    const devices = seen(role);
    const saved = switchEntries(applied, role);
    const entries = switchEntries(body, role);
    const head = !same([...saved].sort(), [...entries].sort())
      ? t("config.sw.pending")
      : !!found?.enabled && !found.last_sweep_at && entries.some((e) => !isAddress(e))
        ? t("config.sw.searching")
        : devices.length
          ? t(role === "core" ? "config.sw.count" : "config.sw.found", { n: devices.length })
          : entries.length
            ? t("config.sw.none")
            : "";
    return <SwitchPart role={role} seen={devices} head={head} />;
  };
  const servers = serverRows(body);
  const vlans = arr(getAt(body, ["infra", "business_vlans"]));
  return (
    <>
      <Sec title={t("config.sec.community")} testId="cfg-sec-community">
        <div id="f-snmp" className="sm:w-56">
          <Community id="snmp" />
          <Bad id="snmp" />
        </div>
      </Sec>
      {part("core")}
      {part("stage")}
      {part("access")}
      {found?.unconfirmed.length ? (
        <p className="border-t border-bg-3 py-3 text-sm text-slate-400" data-testid="cfg-unconfirmed">
          {t("config.sw.unconfirmed", { list: found.unconfirmed.map((x) => (x.name ? `${x.address} (${x.name})` : x.address)).join(", ") })}
        </p>
      ) : null}
      <Sec title={t("config.sec.servers")} testId="cfg-sec-servers">
        <Rows
          id="sv"
          rows={servers.map((r) => ({ ...r }) as Obj)}
          was={serverRows(applied).map((r) => ({ ...r }) as Obj)}
          onChange={(rows) => set(setServerRows(body, rows.map((r) => ({ ...(r as object), name: str(r.name), address: str(r.address).trim() }))))}
          columns={[
            { key: "name", label: t("config.field.name"), w: "sm:w-52" },
            { key: "address", label: "IP", w: "sm:w-40" },
          ]}
          add={t("config.addServer")}
          fresh={() => ({ name: "", address: "" })}
          movable
        />
      </Sec>
      <Sec title={t("config.sec.vlans")} testId="cfg-sec-vlans">
        <Rows
          id="vlan"
          rows={vlans}
          was={arr(getAt(applied, ["infra", "business_vlans"]))}
          onChange={(rows) => set(setVLANs(body, rows))}
          columns={[
            { key: "vlan", label: "VLAN", w: "sm:w-20", range: [1, 4094] },
            { key: "name", label: t("config.field.name"), w: "sm:w-40" },
            { key: "purpose", label: t("config.field.purpose"), w: "sm:w-28", options: (["player", "production", "media", "server", "ob", "staff", "lops", "other"] as const).map((k) => [k, t(`config.purpose.${k}`)]) },
            { key: "target", label: t("config.field.target"), w: "sm:w-52", cell: (r, i) => <CoreBox id={`vlan.${i}.target`} value={str(r.target)} onChange={(v) => set(setVLANs(body, vlans.map((x, j) => (j === i ? { ...x, target: v } : x))))} /> },
          ]}
          add={t("config.addVlan")}
          fresh={() => ({ name: "", purpose: "player", target: cores(body)[0] ?? "" })}
        />
      </Sec>
      <DHCPPart />
    </>
  );
}

// A switch takes one login every 30 seconds and one session at a time. A
// request that comes too early is made again by itself (run) instead of
// being an error; wait counts the seconds down.
function useAgain(error: unknown, run: () => void) {
  const [wait, setWait] = useState(0);
  const again = useRef(0);
  const last = useRef(run);
  last.current = run;
  useEffect(() => {
    if (!(error instanceof ApiError) || again.current >= 3) return;
    const s = error.reason === "dhcp_rate_limited" ? Number(error.params?.retry_after_seconds) || 30 : error.reason === "dhcp_busy" ? 5 : 0;
    if (!s) return;
    again.current++;
    setWait(s);
  }, [error]);
  useEffect(() => {
    if (!wait) return;
    const id = window.setTimeout(() => {
      setWait(wait - 1);
      if (wait === 1) last.current();
    }, 1000);
    return () => window.clearTimeout(id);
  }, [wait]);
  return {
    wait,
    start: () => {
      again.current = 0;
      last.current();
    },
  };
}

// One press saves, applies and tries the login.
function useLoginTest(test: ReturnType<typeof useDHCPActions>["test"], ready: boolean) {
  const { revision, save } = useForm();
  const [after, setAfter] = useState<number | null>(null);
  const { mutate } = test;
  const { wait, start } = useAgain(test.error, () => mutate());
  useEffect(() => {
    if (after === null || !ready || revision <= after) return;
    setAfter(null);
    mutate();
  }, [after, ready, revision, mutate]);
  return {
    wait,
    start: () => {
      if (ready) return start();
      setAfter(revision);
      save();
    },
  };
}

function DHCPPart() {
  const { t } = useTranslation();
  const { ws, body, applied, set, patch, secrets, saving } = useForm();
  const act = useDHCPActions(ws);
  const at = ["diagnostics", "dhcp"];
  const saved = getAt(body, at);
  const d: Obj = isObj(saved) ? saved : {};
  const kind = str(d.kind);
  const cisco = kind.startsWith("cisco");
  const change = (v: Obj) => patch(at, Object.fromEntries(Object.entries({ kind: "", ...d, ...v } as Obj).filter(([, x]) => x !== undefined && x !== "" && x !== false).concat([["kind", str(v.kind ?? d.kind)]])));
  // The boxes of another way of reading start over: only the way itself is marked.
  const was = (key: string) => (str(getAt(applied, [...at, "kind"])) === kind ? <WasAt path={[...at, key]} undo={() => change({ [key]: getAt(applied, [...at, key]) })} /> : null);
  const pick = (k: string) => {
    if (!k) set(setAt(body, at, { kind: "" }) as Obj);
    else if (k === "kea") change({ kind: k, address: undefined, port: undefined, ssh_host_key: undefined, ssh_legacy_algorithms: undefined, enable_password: undefined });
    else change({ kind: k, url: undefined, port: undefined, address: str(d.address) || cores(body)[0], ...(k === "cisco_telnet" ? { ssh_host_key: undefined, ssh_legacy_algorithms: undefined } : {}) });
  };
  const ready = kind !== "" && same(getAt(applied, at), saved) && !secrets.dhcp && !secrets.dhcpEnable;
  const login = useLoginTest(act.test, ready);
  const probed = act.probeHostKey.data;
  const reading = useAgain(act.probeHostKey.error, () => act.probeHostKey.mutate({ address: str(d.address), port: Number(d.port) || 22, ssh_legacy_algorithms: d.ssh_legacy_algorithms === true }));
  const readingNow = act.probeHostKey.isPending || reading.wait > 0;
  const keyBox = (
    <div className="space-y-2" data-testid="cfg-hostkey">
      <div className="flex flex-wrap items-center gap-3">
        <button type="button" className={button} disabled={!str(d.address) || readingNow} onClick={reading.start} data-testid="cfg-hostkey-read">
          <KeyRound className="h-4 w-4" aria-hidden />
          {t(readingNow ? "config.hostKeyReading" : "config.hostKeyRead")}
        </button>
        {probed && probed.public_key !== d.ssh_host_key ? (
          <button type="button" className={button} onClick={() => change({ ssh_host_key: probed.public_key })} data-testid="cfg-hostkey-trust">
            {t("config.hostKeyTrust")}
          </button>
        ) : null}
        {probed ? <span className="break-all text-xs text-slate-300">{probed.fingerprint_sha256}</span> : null}
      </div>
      {readingNow ? null : <ErrorText error={act.probeHostKey.error} />}
    </div>
  );
  return (
    <Sec title={t("config.sec.dhcp")} testId="cfg-sec-dhcp">
      <Row>
        <Field id="dhcp.kind" label={t("config.field.dhcpKind")} w="sm:w-32" half after={<WasAt path={[...at, "kind"]} show={(v) => t(`config.dhcpKind.${str(v) || "none"}` as "config.dhcpKind.none")} undo={() => patch(at, getAt(applied, at))} />}>
          <Pick id="dhcp.kind" value={kind} onChange={pick} options={[["", t("config.dhcpKind.none")], ...(["cisco_ssh", "cisco_telnet", "kea"] as const).map((k): [string, string] => [k, t(`config.dhcpKind.${k}`)])]} />
        </Field>
        {cisco ? (
          <Field id="dhcp.address" label={t("config.field.dhcpDevice")} w="sm:w-48" after={was("address")}>
            <CoreBox id="dhcp.address" value={str(d.address)} onChange={(v) => change({ address: v })} />
          </Field>
        ) : null}
        {kind === "kea" ? (
          <Field id="dhcp.url" label={t("config.field.keaUrl")} w="sm:w-72" after={was("url")}>
            <Box id="dhcp.url" value={str(d.url)} placeholder={"http://10.0.0.5:8000"} onChange={(v) => change({ url: v.trim() })} />
          </Field>
        ) : null}
        {kind ? (
          <>
            <Field id="dhcp.username" label={t("config.field.username")} w="sm:w-36" half after={was("username")}>
              <Box id="dhcp.username" value={str(d.username)} onChange={(v) => change({ username: v })} />
            </Field>
            <Field id="dhcp.password" label={t("config.field.password")} w="sm:w-36" half>
              <SecretBox id="dhcp.password" name="dhcp" unset={t("config.notFilled")} />
            </Field>
          </>
        ) : null}
        {cisco ? (
          <Field id="dhcp.enable" label={t("config.field.enablePassword")} w="sm:w-36" half>
            <SecretBox id="dhcp.enable" name="dhcpEnable" unset={t("config.leaveEmpty")} />
          </Field>
        ) : null}
      </Row>
      {cisco && !secrets.dhcp && !secretSet(body, "dhcp") ? <p className="text-sm text-state-degraded">{t("config.dhcpNoPassword")}</p> : null}
      {kind === "cisco_ssh" && !str(d.ssh_host_key) ? (
        <>
          <p className="text-sm text-state-degraded">{t("config.hostKeyFirst")}</p>
          {keyBox}
        </>
      ) : null}
      {cisco ? (
        <div className="space-y-1">
          <button type="button" className={button} disabled={act.test.isPending || login.wait > 0 || saving} onClick={login.start} data-testid="cfg-dhcp-test">
            {t(ready ? "config.tryLogin" : "config.saveAndTry")}
          </button>
          {login.wait > 0 ? (
            <p className="text-xs text-slate-400" data-testid="cfg-dhcp-wait">
              {t("config.loginWait", { n: login.wait })}
            </p>
          ) : (
            <ErrorText error={act.test.error} />
          )}
          {act.test.data ? (
            <p className="text-sm text-state-normal" data-testid="cfg-dhcp-test-ok">
              {t("config.loginOk")}
            </p>
          ) : null}
        </div>
      ) : null}
      {kind ? (
        <Fold title={t("config.advanced")} testId="cfg-dhcp-fold">
          <Row>
            {cisco ? (
              <Field id="dhcp.port" label={t("config.field.port")} w="sm:w-28" half after={was("port")}>
                <Box id="dhcp.port" range={[1, 65535]} value={str(d.port)} placeholder={kind === "cisco_ssh" ? "22" : "23"} onChange={(v) => change({ port: v ? Number(v) : undefined })} />
              </Field>
            ) : null}
            <Field id="dhcp.refresh" label={t("config.field.refresh")} w="sm:w-40" half after={was("refresh_seconds")}>
              <Box id="dhcp.refresh" range={[30, 3600]} value={str(d.refresh_seconds)} placeholder={"60"} onChange={(v) => change({ refresh_seconds: v ? Number(v) : undefined })} />
            </Field>
            {kind === "cisco_ssh" ? (
              <Field id="dhcp.key" label={t("config.field.hostKey")} w="sm:w-96" after={was("ssh_host_key")}>
                <Box id="dhcp.key" value={str(d.ssh_host_key)} placeholder={"SHA256:…"} onChange={(v) => change({ ssh_host_key: v })} />
              </Field>
            ) : null}
          </Row>
          {kind === "cisco_ssh" ? (
            <>
              {str(d.ssh_host_key) ? keyBox : null}
              <Check id="dhcp.legacy" checked={d.ssh_legacy_algorithms === true} onChange={(v) => change({ ssh_legacy_algorithms: v })}>
                {t("config.field.sshLegacy")}
              </Check>
            </>
          ) : null}
        </Fold>
      ) : null}
    </Sec>
  );
}

// ---- Wireless --------------------------------------------------------------

const down = (list: PingResult[]) => list.filter((a) => a.state === "down").length;

interface UniFiTest {
  error: string;
  aps: number;
  sites: string[];
}

export function WirelessPage() {
  const { t, i18n } = useTranslation();
  const { ws, body, applied, secrets } = useForm();
  const at = ["integrations", "unifi"];
  const saved = getAt(body, at);
  const u: Obj = isObj(saved) ? saved : {};
  const test = useMutation({
    mutationFn: () => api<UniFiTest>("POST", `/api/workspaces/${encodeURIComponent(ws)}/unifi/test`, { url: str(u.url), username: str(u.username), password: secrets.unifi || undefined, sites: words(u.sites), verify_tls: u.verify_tls === true }),
  });
  const word = (code: string) => t((i18n.exists(`config.unifiError.${code}`) ? `config.unifiError.${code}` : "config.unifiError.other") as "config.unifiError.other");
  const now = useNow();
  const live = useLive(ws);
  const snapshot = domainView<InfraView>(live, "infra", now).body?.snapshot;
  const aps = useMemo(() => (domainView<PingView>(live, "ping", now).body?.targets ?? []).filter((x) => x.group === AP_GROUP), [live, now]);
  const [all, setAll] = useState(false);
  const on = getAt(applied, [...at, "enabled"]) === true && str(getAt(applied, [...at, "url"])) !== "";
  const wireless = snapshot?.wireless;
  const error = wireless?.controller.error;
  const left = wireless?.targets?.left ?? [];
  const reason = (code: string) => t((i18n.exists(`config.apLeft.${code}`) ? `config.apLeft.${code}` : "config.apLeft.other") as "config.apLeft.other");
  // Read or not: the controller was asked, and what it said is in the list.
  const read = wireless?.controller.scrape === "up";
  const head = aps.length ? (down(aps) ? t("config.apsDown", { n: aps.length, down: down(aps) }) : t("config.sw.count", { n: aps.length })) : error ? "" : !read ? t("config.apsReading") : left.length ? "" : t("config.apsNone");
  const shown = [...aps].sort((a, b) => Number(b.state === "down") - Number(a.state === "down") || a.name.localeCompare(b.name, undefined, { numeric: true })).slice(0, all ? undefined : 12);
  return (
    <>
      <Sec title={t("config.sec.unifi")} testId="cfg-sec-unifi">
        <CheckAt id="unifi" path={[...at, "enabled"]}>
          {t("config.field.unifiOn")}
        </CheckAt>
        <Row>
          <TextAt id="unifi.url" path={[...at, "url"]} label={t("config.field.unifiUrl")} w="sm:w-72" placeholder={"https://10.0.0.5"} />
          <TextAt id="unifi.username" path={[...at, "username"]} label={t("config.field.username")} half />
          <Field id="unifi.password" label={t("config.field.password")} half>
            <SecretBox id="unifi.password" name="unifi" />
          </Field>
        </Row>
        <Row>
          <ListAt names id="unifi.sites" path={[...at, "sites"]} label={t("config.sitesLabel")} w="sm:w-72" placeholder={t("config.sitesAll")} />
        </Row>
        <CheckAt id="unifi.tls" path={[...at, "verify_tls"]}>
          {t("config.field.verifyTls")}
        </CheckAt>
        <div className="flex flex-wrap items-center gap-3">
          <button type="button" className={button} disabled={!str(u.url) || !str(u.username) || test.isPending} onClick={() => test.mutate()} data-testid="cfg-unifi-test">
            {t("config.tryLogin")}
          </button>
          {test.data ? (
            <span className={cn("text-sm", test.data.error ? "text-state-critical" : "text-state-normal")} data-testid="cfg-unifi-result" data-code={test.data.error}>
              {test.data.error ? word(test.data.error) : t("config.unifiOk", { n: test.data.aps })}
            </span>
          ) : null}
          <ErrorText error={test.error} />
        </div>
      </Sec>
      {u.enabled === true && str(u.url) && !on ? (
        <Sec title={t("config.apsTitle")} testId="cfg-sec-aps">
          <p className="text-sm text-slate-300" data-testid="cfg-aps-unsaved">
            {t("config.apsUnsaved")}
          </p>
        </Sec>
      ) : null}
      {on ? (
        <Sec title={t("config.apsTitle")} testId="cfg-sec-aps">
          {error ? (
            <p className="text-sm text-state-critical" data-testid="cfg-aps-error">
              {word(error)}
            </p>
          ) : null}
          <p className="text-sm text-slate-300" data-testid="cfg-aps-head">
            {head}
          </p>
          {left.length ? (
            <ul className="space-y-0.5 text-sm text-state-degraded" data-testid="cfg-aps-left">
              {left.map((x) => (
                <li key={`${x.name} ${x.reason}`}>
                  {x.name}
                  {t("config.colon")}
                  {reason(x.reason)}
                </li>
              ))}
            </ul>
          ) : null}
          <Devices devices={shown.map((a) => ({ address: a.address, name: a.name === a.address ? "" : a.name, silent: a.state === "down" }))} />
          {aps.length > shown.length ? (
            <button type="button" className="text-sm text-sky-300 hover:underline" onClick={() => setAll(true)}>
              {t("config.apsAll", { n: aps.length })}
            </button>
          ) : null}
        </Sec>
      ) : null}
    </>
  );
}

// ---- Feishu ----------------------------------------------------------------

export function FeishuPage() {
  const { t } = useTranslation();
  const { ws, body, applied, patch, secrets } = useForm();
  const at = ["notifications", "feishu"];
  const saved = getAt(body, at);
  const f: Obj = isObj(saved) ? saved : {};
  const bot = ["notifications", "feishu_bot"];
  const on = categoriesOn(f);
  const running = getAt(applied, at);
  const before: Obj = isObj(running) ? running : {};
  const ran = categoriesOn(before);
  // Every category the choice was made against is kept with it, so a new
  // one that is turned off here stays off.
  const toggle = (c: string) => patch(at, { ...f, categories: on.includes(c) ? on.filter((x) => x !== c) : [...on, c], known_categories: [...CATEGORIES] });
  // Without a webhook the app sends the alerts (channelOf in internal/app).
  const byApp = f.enabled === true && !secretSet(body, "webhook") && !secrets.webhook && getAt(body, [...bot, "enabled"]) === true;
  const chat = str(getAt(body, [...bot, "chat"]));
  const ready =
    getAt(applied, [...at, "enabled"]) === true && same(getAt(applied, at), saved) && !secrets.webhook && !secrets.sign && (!byApp || (same(getAt(applied, bot), getAt(body, bot)) && !secrets.bot));
  return (
    <>
      <Sec title={t("config.sec.feishu")} testId="cfg-sec-feishu">
        <FeishuNotice ws={ws} />
        <CheckAt id="feishu" path={[...at, "enabled"]}>
          {t("config.field.feishuOn")}
        </CheckAt>
        <Row>
          <Field id="webhook" label={t("config.field.webhook")} w="sm:w-72">
            <SecretBox id="webhook" name="webhook" unset="https://open.feishu.cn/open-apis/bot/v2/hook/…" />
          </Field>
          <Field id="sign" label={t("config.field.sign")}>
            <SecretBox id="sign" name="sign" unset={t("config.leaveEmpty")} />
          </Field>
          <ListAt id="mentions" path={[...at, "mentions"]} label={t("config.field.mentions")} w="sm:w-36" placeholder={"all, ou_…"} />
          <PickAt
            id="cardLanguage"
            path={[...at, "language"]}
            label={t("config.field.cardLanguage")}
            w="sm:w-28"
            half
            fallback="zh-CN"
            options={[
              ["zh-CN", "中文"],
              ["en-US", "English"],
            ]}
          />
        </Row>
        {byApp ? (
          <p className="text-xs text-slate-400" data-testid="cfg-by-app">
            {chat ? t("config.byApp", { chat }) : t("config.byAppNoChat")}
          </p>
        ) : null}
        <Row>
          <TextAt id="sustain_seconds" path={[...at, "sustain_seconds"]} label={t("config.field.sustain_seconds")} w="sm:w-64" range={[4, 3600]} placeholder={t("config.sustainDefault")} />
          <TextAt id="recover_seconds" path={[...at, "recover_seconds"]} label={t("config.field.recover_seconds")} w="sm:w-44" range={[10, 3600]} placeholder={t("config.recoverDefault")} />
        </Row>
        <fieldset>
          <legend className="pb-1 text-xs text-slate-400">{t("config.categoriesLabel")}</legend>
          <div className="grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-[repeat(3,minmax(0,16rem))]">
            {CATEGORIES.map((c) => (
              <Check key={c} id={`category.${c}`} checked={on.includes(c)} onChange={() => toggle(c)}>
                {t(`config.category.${c}`)}
              </Check>
            ))}
          </div>
          {same(on, ran) ? null : (
            <Was
              text={(["wasChecked", "wasUnchecked"] as const)
                .map((k) => ({ k, names: CATEGORIES.filter((c) => on.includes(c) !== ran.includes(c) && ran.includes(c) === (k === "wasChecked")).map((c) => t(`config.category.${c}`)) }))
                .filter((x) => x.names.length)
                .map((x) => t(`config.${x.k}`, { names: x.names.join(t("config.listSep")) }))
                .join(" · ")}
              onUndo={() => patch(at, { ...f, categories: before.categories, known_categories: before.known_categories })}
            />
          )}
        </fieldset>
        {ready ? <FeishuTest ws={ws} /> : f.enabled === true ? <p className="text-xs text-slate-400">{t("config.feishuApplyFirst")}</p> : null}
      </Sec>
      <Sec title={t("config.sec.bot")} testId="cfg-sec-bot">
        <CheckAt id="bot" path={[...bot, "enabled"]}>
          {t("config.field.botOn")}
        </CheckAt>
        {getAt(body, [...bot, "enabled"]) === true ? (
          <>
            <Row>
              <TextAt id="bot.app_id" path={[...bot, "app_id"]} label={"App ID"} w="sm:w-52" placeholder={"cli_…"} />
              <Field id="bot.secret" label={"App Secret"} w="sm:w-52">
                <SecretBox id="bot.secret" name="bot" />
              </Field>
              <TextAt id="bot.chat" path={[...bot, "chat"]} label={t("config.field.chat")} w="sm:w-52" />
            </Row>
            <CheckAt id="bot.delete" path={[...bot, "delete_apply"]}>
              {t("config.field.deleteApply")}
            </CheckAt>
            {getAt(body, [...bot, "delete_apply"]) === true ? (
              <Row>
                <TextAt id="bot.delete_as" path={[...bot, "delete_as"]} label={t("config.field.deleteAs")} w="sm:w-52" />
              </Row>
            ) : null}
            <Fold title={t("config.advanced")} testId="cfg-bot-fold">
              <CheckAt id="bot.lark" path={[...bot, "lark"]}>
                {t("config.field.lark")}
              </CheckAt>
              <p className="max-w-2xl text-xs leading-snug text-slate-400">{t("config.botSetup")}</p>
            </Fold>
          </>
        ) : null}
      </Sec>
    </>
  );
}
