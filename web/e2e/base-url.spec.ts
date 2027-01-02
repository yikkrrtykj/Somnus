import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";
import type { Session } from "./monitor";
import { resolveBase } from "./server";
import { forgetLanguage } from "./test";

interface Stub {
  url: string;
  calls: string[];
  language: string;
  badPaths: string[];
  authMismatches: string[];
  close: () => Promise<void>;
}

async function startStub(label: string): Promise<Stub> {
  const stub: Stub = {
    url: "",
    calls: [],
    language: "en-US",
    badPaths: [],
    authMismatches: [],
    close: async () => {},
  };
  const cookie = `somnus_session=${label}`;
  const csrf = `csrf-${label}`;
  const srv: Server = createServer((req, res) => {
    const path = req.url ?? "";
    stub.calls.push(`${req.method} ${path}`);
    if (path.startsWith("//")) stub.badPaths.push(path);
    res.setHeader("Content-Type", "application/json");
    if (req.method === "POST" && path === "/api/auth/login") {
      res.setHeader("Set-Cookie", `${cookie}; HttpOnly; Path=/`);
      res.end(JSON.stringify({ data: { csrf_token: csrf } }));
      return;
    }
    if (path === "/api/me/preferences") {
      if (req.headers.cookie !== cookie || req.headers["x-csrf-token"] !== csrf) {
        stub.authMismatches.push(`${req.method} ${path}: cookie=${String(req.headers.cookie)} csrf=${String(req.headers["x-csrf-token"])}`);
        res.statusCode = 401;
        res.end(JSON.stringify({ error: "unauthorized" }));
        return;
      }
      if (req.method === "GET") {
        res.end(JSON.stringify({ data: { language: stub.language } }));
        return;
      }
      if (req.method === "PUT") {
        let body = "";
        req.on("data", (c: Buffer) => (body += c.toString()));
        req.on("end", () => {
          const parsed = JSON.parse(body || "{}") as { language?: string };
          stub.language = parsed.language ?? "";
          res.end(JSON.stringify({ data: { language: stub.language } }));
        });
        return;
      }
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not_found" }));
  });
  await new Promise<void>((resolve) => srv.listen(0, "127.0.0.1", () => resolve()));
  stub.url = `http://127.0.0.1:${(srv.address() as AddressInfo).port}`;
  stub.close = () => new Promise<void>((resolve) => srv.close(() => resolve()));
  return stub;
}

test("resolveBase normalizes empty, whitespace, and trailing slashes", () => {
  // Without an address it goes by the environment, which may name a server.
  const was = process.env.E2E_BASE_URL;
  try {
    delete process.env.E2E_BASE_URL;
    expect(resolveBase(undefined)).toBe("http://127.0.0.1:18191");
    process.env.E2E_BASE_URL = "http://127.0.0.1:28191/";
    expect(resolveBase(undefined)).toBe("http://127.0.0.1:28191");
  } finally {
    if (was === undefined) delete process.env.E2E_BASE_URL;
    else process.env.E2E_BASE_URL = was;
  }
  expect(resolveBase("")).toBe("http://127.0.0.1:18191");
  expect(resolveBase("   ")).toBe("http://127.0.0.1:18191");
  expect(resolveBase("http://127.0.0.1:28191")).toBe("http://127.0.0.1:28191");
  expect(resolveBase("  http://127.0.0.1:28191///  ")).toBe("http://127.0.0.1:28191");
});

test("forgetLanguage follows the given baseURL without double slashes and isolates sessions per origin", async () => {
  const a = await startStub("a");
  const b = await startStub("b");
  try {
    const sessions = new Map<string, Session>();
    await forgetLanguage(sessions, "admin", `${a.url}/`);
    expect(a.badPaths).toEqual([]);
    expect(a.authMismatches).toEqual([]);
    expect(a.language).toBe("");
    expect(a.calls).toEqual(["POST /api/auth/login", "GET /api/me/preferences", "PUT /api/me/preferences"]);

    await forgetLanguage(sessions, "admin", `${b.url}/`);
    expect(b.badPaths).toEqual([]);
    expect(b.authMismatches).toEqual([]);
    expect(b.language).toBe("");
    expect(b.calls).toEqual(["POST /api/auth/login", "GET /api/me/preferences", "PUT /api/me/preferences"]);
    expect(sessions.size).toBe(2);
  } finally {
    await Promise.all([a.close(), b.close()]);
  }
});
