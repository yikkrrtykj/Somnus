#!/usr/bin/env bash
# Run TestRealTrace against the real somnus-probe in a network of its own:
#
#   mon - core - firewall (hides addresses) - isp - a | b - far - target
#
# Each is a network namespace of this machine, so the kernel itself answers
# as the router. Needs root, iproute2 and iptables; nothing leaves the
# namespaces.
#
# usage: trace_isolated.sh <somnus-probe> <routetrace.test>
set -eu

PROBE=$(realpath "$1")
TEST_BIN=$(realpath "$2")
TAG=somnus-trace-$$
NODES="mon core fw isp a b far target"
LOG=$(mktemp)
PID=""
cleanup() {
  if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; fi
  for n in $NODES; do ip netns del "$TAG-$n" 2>/dev/null || true; done
  rm -f "$LOG"
}
trap cleanup EXIT INT TERM

on() {
  local node=$1
  shift
  ip netns exec "$TAG-$node" "$@"
}
for n in $NODES; do
  ip netns add "$TAG-$n"
  on "$n" ip link set lo up
  # Answer every packet that ends here, not one a second.
  on "$n" sysctl -qw net.ipv4.ip_forward=1 net.ipv4.icmp_ratelimit=0
done
# link <node> <address> <node> <address>, both of a /30
link() {
  ip link add "to-$3" netns "$TAG-$1" type veth peer name "to-$1" netns "$TAG-$3"
  on "$1" ip addr add "$2/30" dev "to-$3"
  on "$1" ip link set "to-$3" up
  on "$3" ip addr add "$4/30" dev "to-$1"
  on "$3" ip link set "to-$1" up
}
link mon 10.0.0.2 core 10.0.0.1
link core 10.0.1.2 fw 10.0.1.1
link fw 198.51.100.2 isp 198.51.100.1
link isp 198.51.101.1 a 198.51.101.2
link isp 198.51.102.1 b 198.51.102.2
link a 198.51.103.1 far 198.51.103.2
link b 198.51.104.1 far 198.51.104.2
link far 203.0.113.1 target 203.0.113.2
on mon ip route add default via 10.0.0.1
on core ip route add default via 10.0.1.1
on fw ip route add default via 198.51.100.1
on fw ip route add 10.0.0.0/30 via 10.0.1.2
on isp ip route add default via 198.51.101.2
on a ip route add default via 198.51.103.2
on a ip route add 198.51.100.0/30 via 198.51.101.1
on b ip route add default via 198.51.104.2
on b ip route add 198.51.100.0/30 via 198.51.102.1
on far ip route add default via 198.51.103.1
on target ip route add default via 203.0.113.1
on fw iptables -t nat -A POSTROUTING -o to-isp -j MASQUERADE

on mon "$PROBE" --listen 127.0.0.1:19115 >"$LOG" 2>&1 &
PID=$!
i=0
until on mon curl -fsS http://127.0.0.1:19115/-/healthy >/dev/null 2>&1; do
  i=$((i + 1))
  [ $i -lt 50 ] || { cat "$LOG" >&2; exit 1; }
  sleep 0.1
done
SOMNUS_PROBE=127.0.0.1:19115 \
  SOMNUS_REROUTE="ip netns exec $TAG-isp ip route replace default via 198.51.102.2" \
  ip netns exec "$TAG-mon" "$TEST_BIN" -test.run '^TestRealTrace$' -test.v
