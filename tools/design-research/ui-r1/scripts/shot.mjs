// Quick screenshot helper for the UI-R1 prototype (design research only).
// usage: node shot.mjs <out.png> <WxH> <hash> [query]
import { createRequire } from "node:module";
const { chromium } = createRequire(import.meta.url)("playwright");
import { fileURLToPath, pathToFileURL } from "node:url";
import path from "node:path";
const [out, size, hash, query = ""] = process.argv.slice(2);
const [w, h] = size.split("x").map(Number);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../prototype/index.html");
const b = await chromium.launch();
const p = await b.newPage({ viewport: { width: w, height: h } });
const errs = [];
p.on("pageerror", (e) => errs.push(String(e)));
p.on("console", (m) => { if (m.type() === "error") errs.push(m.text()); });
await p.goto(pathToFileURL(root).href + (query ? "?" + query : "") + "#" + hash);
await p.waitForTimeout(400);
await p.screenshot({ path: out });
const m = await p.evaluate(() => ({ sw: document.documentElement.scrollWidth, sh: document.documentElement.scrollHeight, iw: innerWidth, ih: innerHeight }));
console.log(JSON.stringify({ out, errs, ...m }));
await b.close();
