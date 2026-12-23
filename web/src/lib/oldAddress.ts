// The previous system had one address per page (/tournament-64-2layer,
// /infra, /ping …); here everything is served at / and the page is in the
// fragment. The server answers any path with this app, so an old address
// ends up here: oldAddress is where to go instead, null for a current one.
export function oldAddress(path: string): string | null {
  const p = path.replace(/\/+$/, "");
  if (p === "" || p === "/index.html") return null;
  if (/^\/(tournament|match)/.test(p)) return "/#/screen/tournament";
  if (/^\/infra/.test(p)) return "/#/screen/infra";
  if (/^\/ping/.test(p)) return "/#/ping";
  if (/^\/topology/.test(p)) return "/#/topology";
  if (/^\/wireless/.test(p)) return "/#/diag?tool=wifi";
  if (/^\/(latency|dhcp|iperf)/.test(p)) return "/#/diag";
  return "/";
}
