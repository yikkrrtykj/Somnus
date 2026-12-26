import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { checkSwitches, type Cable, type Level } from "@/live/switchCheck";
import type { TopoPublished } from "@/live/topology";
import { cn } from "@/lib/utils";
import { Panel } from "../ui";

const COLOR: Record<Level, string> = { bad: "text-state-critical", warn: "text-state-degraded", info: "text-slate-400" };

// The cables of the topology by name. Two devices of one name say nothing.
function cablesOf(topo?: TopoPublished): Cable[] {
  const nodes = topo?.nodes ?? [];
  const of = new Map(nodes.filter((n) => nodes.every((x) => x === n || x.name.toLowerCase() !== n.name.toLowerCase())).map((n) => [n.id, n]));
  return (topo?.edges ?? []).flatMap((e) => {
    const [a, b] = [of.get(e.a.device_id), of.get(e.b.device_id)];
    if (e.validity !== "valid" || !a || !b) return [];
    return [
      { device: a.name, port: e.a.port_name, peer: b.name, peerPort: e.b.port_name, peerCore: b.role === "core" },
      { device: b.name, port: e.b.port_name, peer: a.name, peerPort: e.a.port_name, peerCore: a.role === "core" },
    ];
  });
}

// The switch configuration check (V1 "show run" check). A configuration
// holds passwords: it stays in this page and goes with it.
export function SwitchCheckPanel({ topo }: { topo?: TopoPublished }) {
  const { t } = useTranslation();
  const cables = useMemo(() => cablesOf(topo), [topo]);
  const [core, setCore] = useState("");
  const [access, setAccess] = useState("");
  const found = useMemo(() => checkSwitches(core, access, cables), [core, access, cables]);
  const box = (id: "core" | "access", value: string, set: (v: string) => void) => (
    <label className="block min-w-0">
      <span className="mb-1 block text-xs text-slate-300">{t(`proto.diag.check.box.${id}`)}</span>
      <textarea
        className="h-48 w-full resize-y rounded border border-bg-3 bg-bg-0 p-2 font-mono text-xs text-slate-100"
        value={value}
        onChange={(e) => set(e.target.value)}
        placeholder={t("proto.diag.check.placeholder")}
        spellCheck={false}
        autoComplete="off"
        data-testid={`check-${id}`}
      />
    </label>
  );
  return (
    <Panel testId="diag-check" title={t("proto.diag.check.title")}>
      <div className="p-2">
        <p className="mb-2 text-xs text-slate-400">{t("proto.diag.check.note")}</p>
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {box("access", access, setAccess)}
          {box("core", core, setCore)}
        </div>
        {core.trim() || access.trim() ? (
          found.length ? (
            <ul className="mt-3 divide-y divide-bg-3 border-t border-bg-3 text-sm" data-testid="check-found" data-n={found.length}>
              {found.map((f) => (
                <li key={`${f.source}-${f.code}`} className="grid grid-cols-[3.5rem_4rem_1fr] gap-x-2 py-1.5" data-code={f.code}>
                  <span className={cn("font-semibold", COLOR[f.level])}>{t(`proto.diag.check.level.${f.level}`)}</span>
                  <span className="text-slate-400">{t(`proto.diag.check.source.${f.source}`)}</span>
                  <span className="min-w-0 text-slate-200">
                    {f.ports ? <span className="mr-2 break-all font-mono text-slate-100">{f.ports}</span> : null}
                    {t(`proto.diag.check.found.${f.code}`, { vlans: f.vlans, other: f.other })}
                    {(f.count ?? 0) > 1 ? <span className="ml-1 text-slate-400">{t("proto.diag.check.count", { n: f.count })}</span> : null}
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="mt-3 text-sm text-slate-300" data-testid="check-clean">
              {t("proto.diag.check.clean")}
            </p>
          )
        ) : null}
      </div>
    </Panel>
  );
}
