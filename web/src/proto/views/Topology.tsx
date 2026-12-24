import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import cytoscape, { type Core } from "cytoscape";
import { Crosshair, Maximize2, Minus, Plus, X } from "lucide-react";
import { ACCENT, DOWN, INK, STATE, UP } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { windowOf, useHistory } from "@/live/history";
import { align, dash, insideAddress, lineInterface, lineReach, neverAnswered, okValue, pingState, type InfraSnapshot, type InfraView, type PingView } from "@/live/infra";
import { businessGraph, discoveredGraph, staleLink, withoutCable, type BizEdge, type BizGraph, type SwitchPort } from "@/live/businessTopo";
import { domainView, useLive, useNow } from "@/live/live";
import { statusOf } from "@/live/tournament";
import { COL_GAP, FAN_STEP, ISOLATED, layeredPositions, NODE_H, NODE_W, portLabelOffsets, portLines, tierRows } from "@/live/topoLayout";
import { portSpeed, slowPort } from "@/live/portGrid";
import { wiring, type NameSide, type Side, type Wire, type Wiring } from "@/live/topoWires";
import { deviceHref, portHref } from "@/live/ports";
import { perSecond, useInspector, usePortTraffic, type InspectorPort, type LearnedPort, type TopoEdge, type TopoPublished } from "@/live/topology";
import { Chart } from "../Chart";
import { PingChart } from "../PingChart";
import { PortGrid, portLook, useSpeed } from "../PortGrid";
import { fmtBps, fmtDateTime, fmtDuration, fmtMs, fmtPct } from "../format";
import { setParam, useHashRoute, useTime } from "../time";
import { StatePill } from "../ui";
import { useEnum } from "../enum";
import { DataState, useNarrow } from "./Bigscreen";

// D4 topology + unified Inspector on the real topology domain and node
// Inspector. The selection lives in the URL (?node= / ?port=). Port data
// carries the server's attribution evidence (C-R01): the UI never joins
// history by IP or ifIndex. Node colour is the worst Ping state of the
// device's targets; a device without targets is unknown, never healthy.

const shape = (kind: string) => (kind === "firewall" ? "hexagon" : kind === "router" || kind === "gateway" ? "diamond" : kind === "server" ? "ellipse" : "round-rectangle");
// Where a device's name goes, as the canvas wants it.
const NAME_AT: Record<NameSide, { lv: string; lh: string; lx: number; ly: number }> = {
  below: { lv: "bottom", lh: "center", lx: 0, ly: 5 },
  above: { lv: "top", lh: "center", lx: 0, ly: -4 },
  left: { lv: "center", lh: "left", lx: -6, ly: 0 },
  right: { lv: "center", lh: "right", lx: 6, ly: 0 },
};
// What is on the canvas but is no device.
const NO_BOX = { w: 1, color: INK.faint, shape: "ellipse" };
// A cable with a port that is down is red; a line that stands for several is
// yellow while others of them still work.
function wireColor(e: { link?: string; ids?: string[] } | undefined, ids: string[] | undefined, dashed: boolean | undefined, valid: Set<string>, down: Set<string>): string {
  const cut = (ids ?? []).filter((id) => down.has(id)).length;
  if (cut) return cut === ids?.length ? STATE.critical : STATE.degraded;
  if (e?.link === "ha") return INK.quiet;
  if (dashed || e?.link === "logical") return INK.dim;
  return e && ids?.length && staleLink({ ids }, valid) ? STATE.stale : INK.faint;
}
const at = (s: string | null | undefined, lang: string) => (s ? fmtDateTime(Date.parse(s) / 1000, lang) : "—");

function Row({ k, v, testId }: { k: string; v: React.ReactNode; testId?: string }) {
  return (
    <div className="grid grid-cols-[minmax(7rem,40%)_minmax(0,1fr)] gap-2 border-b border-bg-3 py-1 text-xs" data-testid={testId}>
      <dt className="text-slate-400">{k}</dt>
      <dd className="min-w-0 break-words tabular-nums text-slate-200">{v}</dd>
    </div>
  );
}

// The traffic of a port over the selected time (15 minutes unless changed).
function PortTraffic({ ws, device, port }: { ws?: string; device: string; port: string }) {
  const { t } = useTranslation();
  const time = useTime();
  const q = usePortTraffic(ws, device, port, time.range, time.now);
  const h = q.data;
  return (
    <div className="mt-2" data-testid="inspector-port-traffic">
      <h4 className="mb-1 text-xs font-semibold uppercase tracking-wide text-slate-400">{t("proto.topo.traffic")}</h4>
      {h && h.t.length ? (
        <Chart
          testId="inspector-port-chart"
          t={h.t}
          range={[h.from, h.to]}
          unit="bps"
          height={130}
          series={[
            { label: t("proto.infra.rx"), color: DOWN, values: h.in },
            { label: t("proto.infra.tx"), color: UP, values: h.out },
          ]}
        />
      ) : (
        <p className="text-xs text-slate-400">{q.isLoading ? t("common.loading") : t("proto.topo.noTraffic")}</p>
      )}
    </div>
  );
}

function PortInspector({ ws, device, p }: { ws?: string; device: string; p: InspectorPort }) {
  const { t, i18n } = useTranslation();
  const en = useEnum();
  const speed = useSpeed();
  const l = p.live;
  const util = l && (l.in_utilization !== null || l.out_utilization !== null) ? Math.max(l.in_utilization ?? 0, l.out_utilization ?? 0) * 100 : null;
  const look = portLook(p);
  const errors = perSecond(l?.in_errors_per_s, l?.out_errors_per_s);
  const discards = perSecond(l?.in_discards_per_s, l?.out_discards_per_s);
  const rate = (v: number | null) => (v === null ? "—" : t("proto.topo.perSecond", { n: v > 0 && v < 0.1 ? "<0.1" : +v.toFixed(1) }));
  // Why there are no numbers, only then.
  const why = l?.validity === "valid" ? "" : l?.validity ? en("validity", l.validity) : en("reason", p.operational.reason);
  return (
    <dl data-testid="inspector-port" className="mt-3">
      <Row k={t("proto.topo.port")} v={p.name} />
      <Row k={t("proto.topo.status")} v={t(`proto.topo.look.${look}`)} testId="inspector-port-status" />
      <Row k={t("proto.topo.speedLabel")} v={`${speed(portSpeed(p)) || "—"}${slowPort(p) ? ` · ${t("proto.topo.slow")}` : ""}`} testId="inspector-port-speed" />
      <Row k={t("proto.infra.rx")} v={fmtBps(l?.in_bps)} testId="inspector-port-rx" />
      <Row k={t("proto.infra.tx")} v={fmtBps(l?.out_bps)} />
      <Row k={t("proto.infra.utilization")} v={fmtPct(util, 1)} />
      <Row k={t("proto.topo.errors")} v={rate(errors)} testId="inspector-port-errors" />
      <Row k={t("proto.topo.discards")} v={rate(discards)} />
      <Row k={t("proto.topo.sampleAt")} v={[at(l?.sampled_at ?? p.operational.sampled_at, i18n.language), why].filter((x) => x && x !== "—").join(" · ") || "—"} testId="inspector-port-sample" />
      {(p.bindings ?? []).map((b) => (
        <Row key={b.service_id} k={b.kind} v={`${b.service} · ${en("role", b.role)}`} />
      ))}
      <a className="mt-3 inline-flex h-7 items-center rounded border border-bg-3 px-2 text-xs font-medium text-slate-200 hover:bg-bg-2" href={portHref(p.id)} data-testid="inspector-port-history">
        {t("ports.open")}
      </a>
      <PortTraffic ws={ws} device={device} port={p.id} />
    </dl>
  );
}

// What the configuration and the probes know of a firewall: its address,
// whether it answers, and which half of a pair it is.
export interface UnitFacts {
  name: string;
  address?: string;
  state: string;
  role?: string;
}

function UnitRows({ u }: { u: UnitFacts }) {
  const { t } = useTranslation();
  const en = useEnum();
  return (
    <div data-testid="inspector-unit">
      <Row k={t("proto.topo.address")} v={dash(u.address)} />
      <Row k="Ping" v={t(`reach.${pingState(u.state)}`)} />
      {u.role && u.role !== "unknown" ? <Row k={t("proto.topo.haRole")} v={en("role", u.role)} /> : null}
    </div>
  );
}

// The latency and loss of a Ping target over the selected time.
function PingTrend({ ws, k }: { ws?: string; k: string }) {
  const { t } = useTranslation();
  const time = useTime();
  const hist = useHistory(ws, [k], time.from, time.to, time.range.mode === "live");
  return (
    <div className="mt-3" data-testid="inspector-ping-trend">
      <h4 className="mb-1 text-xs font-semibold text-slate-200">{t("proto.ping.rttTrend")}</h4>
      <PingChart height={120} hist={hist.data?.series[0]} window={windowOf(hist.data)} />
    </div>
  );
}

// An ISP line or a server: no device of the inventory, but its Ping, and for
// a line its interface and traffic, are known.
export function ItemInspector({ ws, id, s, ping }: { ws?: string; id: string; s: InfraSnapshot; ping?: PingView }) {
  const { t } = useTranslation();
  const en = useEnum();
  const line = id.startsWith("isp:") ? s.wan.lines?.find((l) => `isp:${l.id}` === id) : undefined;
  const gw = line ? s.gateways?.find((g) => g.kind === "isp_gateway" && !!line.gateway && g.address === line.gateway) : s.gateways?.find((g) => `srv:${g.id}` === id);
  if (!line && !gw) return <p className="text-sm text-slate-400">{t("proto.topo.itemGone")}</p>;
  const key = gw ? ping?.targets?.find((p) => p.address === gw.address)?.key : undefined;
  const silent = neverAnswered(gw);
  const traffic = line ? align([line.in.points, line.out.points]) : null;
  const rate = (d: { bps: number | null; validity: string }) => fmtBps(d.validity === "valid" ? d.bps : null);
  return (
    <div data-testid="inspector-item">
      <dl>
        <Row
          k={t(line ? "proto.topo.gatewayRtt" : "proto.topo.rtt")}
          v={!gw ? t("proto.topo.noGateway") : silent ? t("proto.topo.gatewaySilent") : <span className="text-lg font-semibold leading-6 text-slate-50">{fmtMs(gw.rtt_ms)}</span>}
          testId="inspector-item-rtt"
        />
        {gw && !silent ? <Row k={t("proto.ping.loss")} v={fmtPct(gw.loss === null ? null : gw.loss * 100, 1)} testId="inspector-item-loss" /> : null}
        <Row k={t("proto.topo.status")} v={<StatePill state={pingState(line ? lineReach(line) : gw?.state)} device />} testId="inspector-item-state" />
        {gw ? <Row k={t(line ? "proto.infra.gateway" : "proto.topo.address")} v={dash(gw.address)} /> : null}
        {line ? (
          <>
            {line.wan_ip ? <Row k={t(insideAddress(line.wan_ip) ? "proto.topo.lineIp" : "proto.topo.wanIp")} v={dash(line.wan_ip)} /> : null}
            <Row k={t("proto.topo.lineInterface")} v={line.state === "unbound" ? en("reason", line.state_reason ?? "unbound") : dash(lineInterface(line, s.discovery))} testId="inspector-item-interface" />
            <Row k={t("proto.wall.downlink")} v={rate(line.in)} testId="inspector-item-down" />
            <Row k={t("proto.wall.uplink")} v={rate(line.out)} testId="inspector-item-up" />
          </>
        ) : null}
      </dl>
      {key ? <PingTrend ws={ws} k={key} /> : null}
      {traffic?.t.length ? (
        <div className="mt-3">
          <h4 className="mb-1 text-xs font-semibold text-slate-200">{t("proto.topo.recentTraffic")}</h4>
          <Chart
            t={traffic.t}
            unit="bps"
            height={120}
            series={[
              { label: t("proto.wall.downlink"), color: DOWN, values: traffic.values[0] ?? [] },
              { label: t("proto.wall.uplink"), color: UP, values: traffic.values[1] ?? [] },
            ]}
          />
        </div>
      ) : null}
    </div>
  );
}

function NodeInspector({ ws, id, portId, unit }: { ws?: string; id: string; portId: string | null; unit?: UnitFacts }) {
  const { t, i18n } = useTranslation();
  const en = useEnum();
  const q = useInspector(ws, id);
  const d = q.data;
  const key = d?.ping?.[0]?.key;
  if (!d) return <DataState status={statusOf(q)} testId="inspector-state" />;
  const port = portId ? d.ports?.find((p) => p.id === portId) : undefined;
  const lines = new Map((d.infra?.wan_lines ?? []).flatMap((l): [string, string][] => (l.port_id ? [[l.port_id, l.name]] : [])));
  const grid = d.ports?.length ? <PortGrid ports={d.ports} lines={lines} selected={port?.id ?? null} onPick={(p) => setParam("port", p === port?.id ? undefined : p)} /> : null;
  if (port)
    return (
      <>
        {grid}
        <PortInspector ws={ws} device={id} p={port} />
      </>
    );
  const r = d.infra?.resources;
  const up = okValue(r?.uptime_seconds);
  const cpu = okValue(r?.cpu_percent);
  const mem = okValue(r?.memory_used_fraction);
  // The addresses of a pair are those of its shared address.
  const own = d.management_addresses?.filter((a) => a !== unit?.address) ?? [];
  return (
    <dl data-testid={`inspector-${d.node.kind}`}>
      {d.ports?.length && !(unit && d.node.ha_vip) ? (
        <a className="mb-2 inline-flex h-7 items-center rounded border border-bg-3 px-2 text-xs font-medium text-slate-200 hover:bg-bg-2" href={deviceHref(d.node.id)} data-testid="inspector-open-device">
          {t("device.open")}
        </a>
      ) : null}
      <Row k={t("proto.topo.kind")} v={en("kind", d.node.kind)} />
      {unit ? <UnitRows u={unit} /> : <Row k={t("proto.topo.status")} v={<StatePill state={pingState(d.node.status)} device />} testId="inspector-state" />}
      {own.length || !unit ? <Row k={t(unit ? "proto.topo.sharedAddress" : "proto.topo.address")} v={own.map(dash).join(", ") || "—"} /> : null}
      {d.serial ? <Row k={t("proto.topo.serial")} v={d.serial} /> : null}
      {r ? (
        <>
          <Row k={t("proto.infra.cpu")} v={fmtPct(cpu)} />
          <Row k={t("proto.infra.mem")} v={fmtPct(mem === null ? null : mem * 100)} />
          <Row k={t("proto.topo.uptime")} v={up === null ? "—" : fmtDuration(up, i18n.language)} />
        </>
      ) : null}
      {(d.ping ?? []).map((p) => (
        <Row key={p.key} k={`Ping ${p.name}`} v={`${t(`reach.${pingState(p.state)}`)} · ${fmtMs(p.rtt_ms)} · ${t("proto.ping.loss")} ${fmtPct(p.loss === null ? null : p.loss * 100, 1)}`} />
      ))}
      {grid}
      {key ? <PingTrend ws={ws} k={key} /> : null}
    </dl>
  );
}

const WIDTH_KEY = "monitor.inspector.portwidth";
const MAX_WIDTH = 1100;

function readWidth(): number {
  try {
    const v = Number(localStorage.getItem(WIDTH_KEY));
    if (v >= 280 && v <= MAX_WIDTH) return v;
  } catch {
    // Per-viewer convenience only.
  }
  // Two rows of 24 ports, and the graph keeps its half.
  return Math.round(Math.min(760, window.innerWidth * 0.55));
}

export function TopologyView({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const now = useNow();
  const live = useLive(ws);
  const view = domainView<TopoPublished>(live, "topology", now);
  const { params } = useHashRoute();
  const narrow = useNarrow();
  const box = useRef<HTMLDivElement>(null);
  const cy = useRef<Core | null>(null);
  // The side each switch was drawn on, and the part of the picture the viewer
  // chose to see: both stay when a switch is added.
  const kept = useRef<{ key: string; sides: Map<string, Side>; chosen?: boolean; zoom?: number; pan?: { x: number; y: number } }>({ key: "", sides: new Map() });
  const [width, setWidth] = useState(readWidth);
  const [query, setQuery] = useState("");
  const nodeId = params.get("node");
  const unitName = params.get("unit");
  const itemId = params.get("item");
  const inspected = useInspector(ws, nodeId);
  const portId = params.get("port");
  const nodes = useMemo(() => view.body?.nodes ?? [], [view.body]);
  const edges = useMemo(() => view.body?.edges ?? [], [view.body]);
  const valid = useMemo(() => new Set(edges.filter((e) => e.validity === "valid").map((e) => e.id)), [edges]);
  const down = useMemo(() => new Set(view.body?.down_edges ?? []), [view.body]);
  const learned = useMemo(() => {
    const at = (list?: LearnedPort[] | null) => new Map((list ?? []).map((p): [string, SwitchPort] => [p.gateway_id, { device: p.device_id, port: p.port_id, name: p.port_name }]));
    return { servers: at(view.body?.server_ports), firewalls: at(view.body?.firewall_ports) };
  }, [view.body]);
  // RC.4 I: the business main chain is the default view; the discovered
  // graph is the detailed view (?view=discovered).
  const mode = params.get("view") === "discovered" ? "discovered" : "business";
  const infra = domainView<InfraView>(live, "infra", now).body?.snapshot;
  const pingBody = domainView<PingView>(live, "ping", now).body;
  const devices = useMemo(() => nodes.map((n) => ({ id: n.id, kind: n.kind, role: n.role, name: n.name, status: n.status, stack_members: n.stack_members, ha_unit: n.ha_unit, ha_vip: n.ha_vip })), [nodes]);
  const firewalls = useMemo(() => {
    const ha = infra?.ha;
    const units = ha?.units ?? [];
    return units.length
      ? units.map((u, i) => ({ id: `${i}`, name: u.name, status: u.reachability.state, at: learned.firewalls.get(u.name) }))
      : ha && ha.state !== "unconfigured" && ha.vip
        ? [{ id: "vip", name: t("proto.topo.firewall"), status: ha.vip_reachability.state, at: learned.firewalls.get("") }]
        : [];
  }, [infra, learned, t]);
  const found = useMemo(() => (mode === "discovered" ? discoveredGraph(devices, edges, firewalls) : null), [mode, devices, edges, firewalls]);
  const laid = useMemo(() => found?.links.map((l) => ({ a: { device_id: l.source }, b: { device_id: l.target } })) ?? [], [found]);
  const biz: BizGraph | null = useMemo(() => {
    if (mode !== "business") return null;
    return businessGraph(
      devices,
      edges,
      {
        isps: (infra?.wan.lines ?? []).map((l) => ({ id: l.id, name: l.name, status: lineReach(l), port: lineInterface(l, infra?.discovery) })),
        firewalls,
        servers: (infra?.gateways ?? [])
          .filter((g) => g.kind === "server")
          .map((g) => ({ id: g.id, name: g.name, status: g.state, at: learned.servers.get(g.id) })),
      },
    );
  }, [mode, devices, edges, infra, learned, firewalls]);
  // Rebuild the graph only when its structure changes; status changes
  // recolour in place (no layout jump on every publication).
  const structure = useMemo(
    () =>
      biz
        ? `biz|${biz.nodes.map((n) => `${n.id}@${n.row}/${n.name}`).join(",")}|${biz.edges.map((e) => `${e.id}/${e.sl ?? ""}/${e.tl ?? ""}/${(e.ids ?? []).join("+")}`).join(",")}`
        : `${found?.nodes.map((n) => `${n.id}/${n.unit ?? ""}`).join(",")}|${found?.links.map((e) => `${e.id}/${e.sl}/${e.tl}`).join(",")}`,
    [biz, found],
  );

  useEffect(() => {
    if (!box.current || !(biz ?? found)?.nodes.length) return;
    let elements: cytoscape.ElementDefinition[];
    let drawn: Wiring | null = null;
    const key = `${ws}|${mode}|${narrow}`;
    const before = kept.current.key === key ? kept.current : null;
    if (biz) {
      const d = (drawn = wiring(biz, { narrow, sides: before?.sides }));
      const place = (id: string) => d.positions.get(id) ?? { x: 0, y: 0 };
      const labels = portLabelOffsets(
        biz.nodes.map((n) => ({ id: n.id, name: n.name, kind: n.kind, ...place(n.id) })),
        d.extras.map((e) => ({ id: e.id, source: e.source, target: e.target, sl: e.sl ?? "", tl: e.tl ?? "" })),
      );
      const end = (id: string, at: Wire["sourceAt"]) => (at ? `${(at.side * NODE_W) / 2}px ${at.dy}px` : joints.has(id) ? "0px 0px" : "outside-to-node");
      const joints = new Set(d.joints.map((j) => j.id));
      const first = d.loose[0] ? place(d.loose[0]) : null;
      elements = [
        // Only the unlinked row is named: tier names (ISP, firewall, core…)
        // are evident from the icons, so they are not drawn.
        ...(first
          ? [
              {
                data: { id: "__layer-unlinked", label: t("proto.topo.layer.unlinked"), layer: true, ...NO_BOX },
                position: narrow ? { x: first.x + 30, y: first.y - 26 } : { x: first.x - 60, y: first.y },
                selectable: false,
                grabbable: false,
                classes: "layer unlinked",
              },
            ]
          : []),
        ...d.joints.map((j) => ({ data: { id: j.id, label: "", layer: true, ...NO_BOX }, position: { x: j.x, y: j.y }, selectable: false, grabbable: false, classes: j.dot ? "joint dot" : "joint" })),
        ...biz.nodes.map((n) => ({
          data: { id: n.id, label: n.name, w: NODE_W, h: d.heights.get(n.id) ?? NODE_H, ...NAME_AT[d.names.get(n.id) ?? "below"], kind: n.kind, color: STATE[pingState(n.status)], shape: shape(n.kind === "isp" ? "router" : n.kind), device: n.device ?? "", unit: n.unit ?? "", item: n.item ?? false },
          position: place(n.id),
          classes: n.source === "configured" ? "placed configured" : "placed",
        })),
        ...d.wires.map((w) => ({
          data: {
            id: w.id,
            source: w.source,
            target: w.target,
            sl: portLines(w.from?.text ?? ""),
            tl: portLines(w.to?.text ?? ""),
            so: w.from?.off ?? 0,
            to: w.to?.off ?? 0,
            sx: w.from?.beside ?? 0,
            tx: w.to?.beside ?? 0,
            sp: end(w.source, w.sourceAt),
            tp: end(w.target, w.targetAt),
            color: wireColor(w.edge, w.ids, w.dashed, valid, down),
            link: w.edge?.link ?? "shared",
            open: w.cable ?? w.edge?.id,
            at: w.edge?.at,
          },
          selectable: Boolean(w.edge) && w.edge?.link !== "logical",
          classes: cn("wire", w.dashed && "logical", w.bonded && "bonded", !w.edge && "shared"),
        })),
        ...d.extras.map((e: BizEdge) => ({
          data: {
            id: e.id,
            source: e.source,
            target: e.target,
            sl: portLines(e.sl ?? ""),
            tl: portLines(e.tl ?? ""),
            so: labels.get(e.id)?.so ?? 0,
            to: labels.get(e.id)?.to ?? 0,
            label: e.link === "ha" ? "HA" : "",
            color: wireColor(e, e.ids, false, valid, down),
            link: e.link,
            open: e.id,
            at: e.at,
          },
          classes: e.link === "logical" ? "logical" : e.link === "ha" ? "ha" : e.bonded ? "bonded" : "",
        })),
      ];
    } else {
      const { nodes: boxes, links } = found ?? { nodes: [], links: [] };
      const positions = layeredPositions(boxes, laid);
      const xs = [...positions.values()].map((p) => p.x);
      const left = (xs.length ? Math.min(...xs) : 0) - COL_GAP;
      // Only devices without a discovered link are named as a group.
      const layers = tierRows(boxes, laid).filter((r) => r.tier === ISOLATED).map((r) => ({
        data: { id: `__layer-${r.tier}`, ...NO_BOX, label: t("proto.topo.layer.unlinked"), layer: true },
        position: { x: left, y: r.y },
        selectable: false,
        grabbable: false,
        classes: r.tier === ISOLATED ? "layer unlinked" : "layer",
      }));
      const labels = portLabelOffsets(
        boxes.map((n) => ({ id: n.id, name: n.name || n.id, kind: n.kind, ...(positions.get(n.id) ?? { x: 0, y: 0 }) })),
        links,
      );
      elements = [
        ...layers,
        ...boxes.map((n) => ({ data: { id: n.id, label: n.name || n.id, kind: n.kind, color: STATE[pingState(n.status)], shape: shape(n.kind), device: n.device, unit: n.unit ?? "", w: NODE_W }, position: positions.get(n.id) })),
        ...links.map((e) => ({
          data: { ...e, sl: portLines(e.sl), tl: portLines(e.tl), so: labels.get(e.id)?.so ?? 0, to: labels.get(e.id)?.to ?? 0, label: e.link === "ha" ? "HA" : "", color: wireColor(e, e.ids, false, valid, down), open: e.id },
          classes: e.link === "logical" ? "logical" : e.link === "ha" ? "ha" : "",
        })),
      ];
    }
    const c = cytoscape({
      container: box.current,
      elements,
      style: [
        {
          selector: "node",
          style: {
            label: "data(label)",
            color: INK.text,
            "font-size": 12,
            "text-valign": "bottom",
            "text-margin-y": 5,
            "text-wrap": "wrap",
            "text-background-color": INK.page,
            "text-background-opacity": 0.7,
            "text-background-padding": "1px",
            "background-color": INK.raised,
            "border-width": 3,
            "border-color": "data(color)",
            shape: "data(shape)" as never,
            width: "data(w)" as never,
            height: NODE_H,
          },
        },
        {
          selector: "node.layer",
          style: { shape: "rectangle", width: 1, height: 1, "background-opacity": 0, "border-width": 0, "text-valign": "center", "text-halign": "left", color: INK.faint, "font-size": 12, "font-weight": "bold" as never, "text-background-opacity": 0, events: "no" as never },
        },
        { selector: "node.unlinked", style: { color: INK.quiet } },
        // The business view: the name beside, above or below its box.
        {
          selector: "node.placed",
          style: { height: "data(h)" as never, "text-valign": "data(lv)" as never, "text-halign": "data(lh)" as never, "text-margin-x": "data(lx)" as never, "text-margin-y": "data(ly)" as never },
        },
        { selector: "node.joint", style: { label: "", shape: "ellipse", width: 1, height: 1, "background-opacity": 0, "border-width": 0, events: "no" as never } },
        { selector: "node.dot", style: { width: 5, height: 5, "background-color": INK.faint, "background-opacity": 1 } },
        { selector: "node:selected", style: { "border-width": 4, "border-color": ACCENT } },
        // Parallel links fan out (bezier step); each end carries its own
        // port right at its device (see portLabelOffsets).
        {
          selector: "edge",
          style: {
            width: 2,
            "line-color": "data(color)",
            "curve-style": "bezier",
            "control-point-step-size": FAN_STEP,
            "source-label": "data(sl)",
            "target-label": "data(tl)",
            "source-text-offset": "data(so)" as never,
            "target-text-offset": "data(to)" as never,
            "text-wrap": "wrap",
            "font-size": 10,
            color: INK.soft,
            "text-background-color": INK.page,
            "text-background-opacity": 0.85,
            "text-background-padding": "1px",
          },
        },
        {
          selector: "edge.wire",
          style: { "curve-style": "straight", "source-endpoint": "data(sp)" as never, "target-endpoint": "data(tp)" as never, "source-text-margin-x": "data(sx)" as never, "target-text-margin-x": "data(tx)" as never },
        },
        { selector: "edge.shared", style: { events: "no" as never } },
        // V1 parity: a port-channel or several cables between two devices
        // is one thick line.
        { selector: "edge.bonded", style: { width: 5 } },
        { selector: "edge:selected", style: { "line-color": ACCENT, width: 4 } },
        // A configured relation that discovery has not confirmed: never
        // drawn like a cable (dashed, thin, no ports).
        { selector: "edge.logical", style: { "line-style": "dashed", "line-dash-pattern": [6, 4] as never, width: 1.5 } },
        // V1 parity: the HA relation of a firewall pair (not a cable).
        { selector: "edge.ha", style: { "line-style": "dotted", width: 2, label: "data(label)", "font-size": 10, color: INK.soft, "text-background-color": INK.page, "text-background-opacity": 1, "text-background-padding": "2px" } },
        { selector: "node.configured", style: { "border-style": "dashed" } },
        // Unknown is told from normal by its outline, not by the shade alone.
        { selector: `node[color = "${STATE.unknown}"]`, style: { "border-style": "dotted" } },
      ],
      // UX-11: layered by network role (see layeredPositions).
      layout: { name: "preset", fit: !biz, padding: 40 },
      wheelSensitivity: 0.3,
      minZoom: 0.2,
      maxZoom: 3,
    });
    if (before?.chosen && before.zoom && before.pan) c.viewport({ zoom: before.zoom, pan: before.pan });
    else if (drawn) {
      // All of it where that can still be read; otherwise from the top, and
      // the rest is a drag away. Never blown up to fill the canvas.
      const all = c.elements().boundingBox();
      const [w, h, top] = [c.width(), c.height(), narrow ? 76 : 44];
      const zoom = Math.min(1.25, Math.max(narrow ? 1 : 0.9, Math.min((w - 40) / all.w, (h - top - 44) / all.h)));
      const x = all.w * zoom <= w - 20 ? (w - all.w * zoom) / 2 - all.x1 * zoom : narrow ? 14 - all.x1 * zoom : w / 2;
      c.viewport({ zoom, pan: { x, y: Math.max(top, (h - all.h * zoom) / 2) - all.y1 * zoom } });
    } else if (c.zoom() > 1.25) {
      c.zoom(1.25);
      c.center();
    }
    if (drawn) {
      // The lines follow a device that is dragged.
      const d = drawn;
      const near = new Map<string, typeof d.joints>();
      for (const j of d.joints) if (j.of) near.set(j.of, [...(near.get(j.of) ?? []), j]);
      c.on("position", "node.placed", (e) => {
        const p = e.target.position();
        const moved = near.get(e.target.id());
        if (!moved) return;
        c.batch(() => {
          const ids = new Set(moved.map((j) => j.id));
          for (const j of moved) {
            if (j.dx !== undefined) c.getElementById(j.id).position("x", p.x + j.dx);
            if (j.dy !== undefined) c.getElementById(j.id).position("y", p.y + j.dy);
          }
          for (const u of d.uprights) {
            if (!u.on.some((id) => ids.has(id))) continue;
            const ys = u.on.map((id) => c.getElementById(id).position("y"));
            c.getElementById(u.top).position("y", Math.min(...ys));
            c.getElementById(u.bottom).position("y", Math.max(...ys));
          }
        });
      });
    }
    kept.current = { key, sides: drawn?.sides ?? new Map(), chosen: before?.chosen };
    c.on("scrollzoom pinchzoom dragpan", () => {
      kept.current.chosen = true;
    });
    c.on("tap", "node", (e) => {
      const [device, unit, item] = [e.target.data("device"), e.target.data("unit"), e.target.data("item")];
      if (e.target.data("layer") || (!device && !unit && !item)) return;
      setParam("port", undefined);
      setParam("item", item ? e.target.id() : undefined);
      setParam("unit", unit || undefined);
      setParam("node", device || undefined);
    });
    // An edge opens its A-side port in that device's Inspector.
    c.on("tap", "edge", (e) => {
      if (e.target.data("link") === "logical") return;
      const edge = edges.find((x) => x.id === e.target.data("open"));
      const at: SwitchPort | undefined = e.target.data("at");
      if (!edge && !at) return;
      setParam("unit", undefined);
      setParam("item", undefined);
      setParam("node", at?.device ?? edge?.a.device_id);
      setParam("port", at?.port ?? edge?.a.port_id);
    });
    c.on("tap", (e) => {
      if (e.target === c) {
        setParam("item", undefined);
        setParam("unit", undefined);
        setParam("node", undefined);
        setParam("port", undefined);
      }
    });
    // What each line stands for, for its colour.
    c.scratch(
      "ids",
      new Map<string, { edge?: { link?: string }; ids?: string[]; dashed?: boolean }>(
        drawn ? [...drawn.wires.map((w): [string, typeof w] => [w.id, w]), ...drawn.extras.map((e): [string, { edge: BizEdge; ids?: string[] }] => [e.id, { edge: e, ids: e.ids }])] : (found?.links ?? []).map((e) => [e.id, { edge: e, ids: e.ids }]),
      ),
    );
    cy.current = c;
    return () => {
      kept.current = { ...kept.current, zoom: c.zoom(), pan: { ...c.pan() } };
      c.destroy();
      cy.current = null;
    };
  }, [structure, i18n.language, narrow, ws]);

  // Status recolour without relayout.
  useEffect(() => {
    const c = cy.current;
    if (!c) return;
    for (const n of (biz ?? found)?.nodes ?? []) c.getElementById(n.id).data("color", STATE[pingState(n.status)]);
    const ids = c.scratch("ids") as Map<string, { edge?: { link?: string }; ids?: string[]; dashed?: boolean }>;
    for (const [id, w] of ids ?? []) c.getElementById(id).data("color", wireColor(w.edge, w.ids, w.dashed, valid, down));
  }, [found, biz, valid, down]);

  // URL → selection.
  useEffect(() => {
    const c = cy.current;
    if (!c) return;
    c.elements().unselect();
    const el = unitName ? c.nodes().filter((n) => n.data("unit") === unitName) : itemId ? c.getElementById(itemId) : nodeId ? c.getElementById(nodeId) : c.collection();
    if (el.nonempty()) el.select();
  }, [nodeId, unitName, itemId, structure]);

  useEffect(() => {
    cy.current?.resize();
  }, [width, narrow, nodeId, unitName, itemId, portId]);

  const zoomBy = (f: number) => {
    const c = cy.current;
    if (!c) return;
    kept.current.chosen = true;
    c.zoom({ level: c.zoom() * f, renderedPosition: { x: c.width() / 2, y: c.height() / 2 } });
  };
  const locate = () => {
    const c = cy.current;
    const q = query.trim().toLowerCase();
    if (!c || !q) return;
    // What is on the picture first; the name of a firewall pair's shared
    // address leads to the pair.
    const box = c.nodes().filter((x) => !x.data("layer") && [x.data("label"), x.id()].some((s) => String(s ?? "").toLowerCase().includes(q)))[0];
    const n = box ? undefined : nodes.find((x) => x.name.toLowerCase().includes(q) || x.id.toLowerCase().includes(q));
    const at = box ?? (n ? c.nodes().filter((x) => x.data("device") === n.id)[0] : undefined);
    if (!at) return;
    kept.current.chosen = true;
    c.animate({ center: { eles: at }, zoom: 1.6 }, { duration: 200 });
    setParam("port", undefined);
    setParam("item", at.data("item") ? at.id() : undefined);
    setParam("unit", at.data("unit") || undefined);
    setParam("node", at.data("device") || undefined);
  };

  const startResize = (e: React.PointerEvent) => {
    const x0 = e.clientX;
    const w0 = width;
    const move = (ev: PointerEvent) => setWidth(Math.min(MAX_WIDTH, Math.max(280, w0 + (x0 - ev.clientX))));
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      setWidth((w) => {
        try {
          localStorage.setItem(WIDTH_KEY, String(w));
        } catch {
          // Per-viewer convenience only.
        }
        return w;
      });
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  if (!view.body)
    return (
      <div className="grid gap-2" data-testid="view-topology">
        <DataState status={view.status} testId="topo-state" />
      </div>
    );
  const node = nodes.find((n) => n.id === nodeId);
  const ha = infra?.ha;
  const member = ha?.units?.find((u) => u.name === unitName);
  const unit: UnitFacts | undefined = !unitName
    ? undefined
    : member
      ? { name: member.name, address: member.address, state: member.reachability.state, role: member.role }
      : { name: unitName, address: ha?.vip, state: ha?.vip_reachability.state ?? "unknown" };
  const item = itemId && infra ? (itemId.startsWith("isp:") ? infra.wan.lines?.find((l) => `isp:${l.id}` === itemId) : infra.gateways?.find((g) => `srv:${g.id}` === itemId)) : undefined;
  const bare = biz ? withoutCable(biz).map((n) => n.name) : [];
  const unlinked = biz ? bare.length : (tierRows(found?.nodes ?? [], laid).find((r) => r.tier === ISOLATED)?.count ?? 0);
  const edge: TopoEdge | undefined = portId ? edges.find((e) => (e.a.device_id === nodeId && e.a.port_id === portId) || (e.b.device_id === nodeId && e.b.port_id === portId)) : undefined;
  const btn = "inline-flex h-7 w-7 items-center justify-center rounded border border-bg-3 bg-bg-1 text-slate-300 hover:bg-bg-2";
  return (
    <div className="flex h-[calc(100vh-7.5rem)] min-h-[420px] min-w-0 gap-0" data-testid="view-topology" data-status={view.status}>
      <div className="relative min-w-0 flex-1 border-t border-bg-3">
        <div className="absolute left-2 top-2 z-10 flex flex-wrap items-center gap-1">
          <input
            className="h-7 w-44 rounded border border-bg-3 bg-bg-0 px-2 text-xs text-slate-200"
            placeholder={t("proto.topo.locatePlaceholder")}
            aria-label={t("proto.topo.locate")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && locate()}
            data-testid="topo-locate"
          />
          <button type="button" className={btn} onClick={locate} title={t("proto.topo.locate")} aria-label={t("proto.topo.locate")}>
            <Crosshair className="h-3.5 w-3.5" aria-hidden />
          </button>
          <button type="button" className={btn} onClick={() => zoomBy(1.25)} title={t("proto.topo.zoomIn")} aria-label={t("proto.topo.zoomIn")} data-testid="topo-zoom-in">
            <Plus className="h-3.5 w-3.5" aria-hidden />
          </button>
          <button type="button" className={btn} onClick={() => zoomBy(1 / 1.25)} title={t("proto.topo.zoomOut")} aria-label={t("proto.topo.zoomOut")}>
            <Minus className="h-3.5 w-3.5" aria-hidden />
          </button>
          <button type="button" className={btn} onClick={() => cy.current?.fit(undefined, 20)} title={t("proto.topo.fit")} aria-label={t("proto.topo.fit")}>
            <Maximize2 className="h-3.5 w-3.5" aria-hidden />
          </button>
          <div className="ml-1 inline-flex overflow-hidden rounded border border-bg-3 text-xs" role="tablist" aria-label={t("proto.topo.viewMode")}>
            {(["business", "discovered"] as const).map((m) => (
              <button
                key={m}
                type="button"
                role="tab"
                aria-selected={mode === m}
                className={cn("h-7 px-2", mode === m ? "bg-bg-3 text-slate-100" : "bg-bg-1 text-slate-400 hover:bg-bg-2")}
                onClick={() => setParam("view", m === "business" ? undefined : m)}
                data-testid={`topo-view-${m}`}
              >
                {t(`proto.topo.views.${m}`)}
              </button>
            ))}
          </div>
          {view.status === "stale" ? <StatePill state="stale" /> : null}
          {unlinked ? (
            <span className="rounded border border-bg-3 bg-bg-0/80 px-1.5 py-0.5 text-xs text-slate-400" title={t("proto.topo.unlinkedWhy", { names: bare.join(", ") })} data-testid="topo-unlinked">
              {t("proto.topo.unlinked", { n: unlinked })}
            </span>
          ) : null}
        </div>
        {biz || found?.cluster ? (
          <div className="absolute bottom-2 left-2 z-10 flex flex-wrap items-center gap-3 rounded border border-bg-3 bg-bg-0/80 px-2 py-1 text-xs text-slate-400" data-testid="topo-legend">
            <span className="inline-flex items-center gap-1">
              <span className="inline-block w-6 border-t-2 border-slate-500" aria-hidden />
              {t("proto.topo.legendPhysical")}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="inline-block w-6 border-t-[5px] border-slate-500" aria-hidden />
              {t("proto.topo.legendBonded")}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="inline-block w-6 border-t-2 border-dashed border-slate-600" aria-hidden />
              {t("proto.topo.legendLogical")}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="inline-block w-6 border-t-2" style={{ borderColor: STATE.critical }} aria-hidden />
              {t("proto.topo.legendDown")}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="inline-block w-6 border-t-2 border-dotted border-slate-400" aria-hidden />
              {t("proto.topo.legendHA")}
            </span>
          </div>
        ) : null}
        {(biz ?? found)?.nodes.length ? (
          <div ref={box} className="absolute inset-0" data-testid="topo-canvas" data-mode={mode} data-logical={(biz?.edges ?? found?.links ?? []).filter((e) => e.link === "logical").length} data-physical={(biz?.edges ?? found?.links ?? []).filter((e) => e.link === "physical").length} data-unlinked={unlinked} data-server-ports={biz ? biz.edges.filter((e) => e.target.startsWith("srv:")).map((e) => e.sl ?? "").join(",") : ""} />
        ) : (
          <p className="absolute inset-0 grid place-items-center text-xs text-slate-400" data-testid="topo-empty">
            {t("proto.topo.empty")}
          </p>
        )}
      </div>
      {nodeId || unit || (itemId && infra) ? (
        <aside
          className={cn("flex min-h-0 flex-col border-bg-3 bg-bg-1", narrow ? "fixed inset-0 z-40" : "relative ml-2 border-l")}
          style={narrow ? undefined : { width }}
          data-testid="inspector"
          aria-label={t("proto.topo.inspector")}
        >
          {!narrow ? (
            <div
              className="absolute -left-1.5 top-0 h-full w-3 cursor-col-resize"
              onPointerDown={startResize}
              role="separator"
              aria-orientation="vertical"
              aria-label={t("proto.topo.resize")}
              data-testid="inspector-resize"
            />
          ) : null}
          <header className="flex items-center justify-between gap-2 border-b border-bg-3 px-3 py-2">
            <h2 className="min-w-0 truncate text-sm font-semibold text-slate-100" data-testid="inspector-title">
              {unit?.name ?? item?.name ?? node?.name ?? nodeId}
              {portId ? ` · ${t("proto.topo.port")} ${edge ? (edge.a.port_id === portId ? edge.a.port_name : edge.b.port_name) : (inspected.data?.ports?.find((p) => p.id === portId)?.name ?? t("proto.topo.portUnnamed"))}` : ""}
            </h2>
            <button
              type="button"
              className={btn}
              onClick={() => {
                setParam("item", undefined);
                setParam("unit", undefined);
                setParam("node", undefined);
                setParam("port", undefined);
              }}
              title={t("common.close")}
              aria-label={t("common.close")}
              data-testid="inspector-close"
            >
              <X className="h-3.5 w-3.5" aria-hidden />
            </button>
          </header>
          <div className="min-h-0 flex-1 overflow-y-auto px-3 py-2">
            {itemId && infra ? (
              <ItemInspector key={itemId} ws={ws} id={itemId} s={infra} ping={pingBody} />
            ) : nodeId ? (
              <NodeInspector ws={ws} id={nodeId} portId={portId} unit={unit} />
            ) : unit ? (
              <dl>
                <UnitRows u={unit} />
                <p className="mt-3 text-sm text-state-degraded" data-testid="inspector-unread">
                  {t("proto.topo.unread")}
                </p>
              </dl>
            ) : null}
          </div>
          <footer className="border-t border-bg-3 px-3 py-1 text-xs text-slate-500">{t("proto.topo.snapshotAt", { time: at(view.body.computed_at, i18n.language) })}</footer>
        </aside>
      ) : null}
    </div>
  );
}
