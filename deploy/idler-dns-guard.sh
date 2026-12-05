#!/usr/bin/env bash
# idler-dns-guard.sh — detect a dead DNS path inside the idlerthing WireGuard
# namespace and recover it, while refusing to thrash the tunnel during a
# provider-wide or registry-wide outage.
#
# Three independent signals per tick:
#   APP      : does the app answer on its published port?  (process liveness)
#   DNS_APP  : can the app's own namespace resolve the feed host?  (the thing that broke)
#   TUNNEL   : can the app's namespace complete raw TCP to the DoT port of the
#              Quad9 secondary, bypassing any resolver answer cache?  (data path)
#   DNS_AUTH : does DNS-over-TLS to Quad9 resolve it from the host, with full
#              certificate validation and no system resolver involved?  (authority)
#
# Decision table:
#   DNS_APP ok                    -> healthy, counter reset
#   DNS_APP fail + DNS_AUTH ok    -> our path is broken -> count, then restart tunnel+app
#   DNS_APP fail + DNS_AUTH fail  -> upstream/registry problem -> ALARM, never restart
#   TUNNEL fail (host control ok) -> tunnel data path dead even if DNS cache
#                                    answers -> counts like DNS_APP fail
#   APP dead                      -> restart the app unit
#
# Usage: idler-dns-guard.sh          normal tick (acts)
#        idler-dns-guard.sh check    report only, never acts, never writes state
#        idler-dns-guard.sh drill    act as if DNS_APP had already failed FAIL_LIMIT times
set -uo pipefail

MODE="${1:-tick}"
FEED_HOST="${IDLER_FEED_HOST:-pulsedmedia.com}"
FAIL_LIMIT="${IDLER_FAIL_LIMIT:-3}"           # consecutive bad ticks before acting
COOLDOWN="${IDLER_COOLDOWN_S:-600}"           # seconds between automatic restarts
MAX_HOURLY="${IDLER_MAX_RESTARTS_HOUR:-2}"    # hard cap on restart churn
STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/idler-dns-guard"
STATE="$STATE_DIR/state"
mkdir -p "$STATE_DIR" || exit 0

# serialize ticks so an overlapping run can never double-restart
if [ "$MODE" != check ]; then
  exec 9>"$STATE_DIR/lock"
  flock -n 9 || { printf '%s tick skipped: previous tick still holds the lock\n' "$(date -u +%FT%TZ)"; exit 0; }
fi

now=$(date +%s)
log() { printf '%s %s\n' "$(date -u +%FT%TZ)" "$*"; }

fails=0; last=0; count=0; count_since=$now; last_alarm=0
[ -f "$STATE" ] && . "$STATE"
save() { printf 'fails=%s\nlast=%s\ncount=%s\ncount_since=%s\nlast_alarm=%s\n' \
  "$fails" "$last" "$count" "$count_since" "$last_alarm" > "$STATE"; }

# hour boundary resets the churn budget
if [ $(( now - count_since )) -ge 3600 ]; then count=0; count_since=$now; fi

# --- signal 0: keep the NetBird relay socket bound to wt0's live addresses.
#     FreeBind=true covers late assignment at boot; when NetBird later hands out
#     a different address, rewrite the socket unit and rebind (proxyd service is
#     stopped first — socket activation refuses to restart while it holds FDs).
#     Only in tick/drill modes; check never mutates.
if [ "$MODE" != check ]; then
  nb_v4=$(ip -4 -o addr show wt0 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -1)
  nb_v6=$(ip -6 -o addr show wt0 2>/dev/null | grep -v "scope link" | awk '{print $4}' | cut -d/ -f1 | head -1)
  sockfile="$HOME/.config/systemd/user/idlerthing-netbird.socket"
  if [ -n "$nb_v4" ] && [ -f "$sockfile" ]; then
    if ! grep -Fqx "ListenStream=$nb_v4:8180" "$sockfile" || ! grep -Fqx "ListenStream=[$nb_v6]:8180" "$sockfile"; then
      log "ACTION: rebinding idlerthing-netbird.socket to wt0 $nb_v4 / $nb_v6"
      awk -v v4="$nb_v4" -v v6="$nb_v6" '
        /^ListenStream=/ { if (!seen++) { print "ListenStream=" v4 ":8180"; print "ListenStream=[" v6 "]:8180" }; next }
        { print }' "$sockfile" > "$sockfile.tmp" && mv "$sockfile.tmp" "$sockfile"
      systemctl --user daemon-reload
      systemctl --user stop idlerthing-netbird.service 2>/dev/null || true
      systemctl --user restart idlerthing-netbird.socket || log "WARN: netbird socket rebind failed"
    fi
  fi
  systemctl --user is-active --quiet idlerthing-netbird.socket || \
    { log "ACTION: starting inactive idlerthing-netbird.socket"; systemctl --user start idlerthing-netbird.socket || log "WARN: netbird socket start failed"; }
fi

# --- signal 1: application liveness (host-side curl; the app image has no curl)
#     curl's -w write-out prints 000 on connect failure, so no `|| echo` fallback:
#     an appended second 000 made a two-line value that fell through to app=up
#     and silently disabled the APP-down restart path (found by 2026-12-05 drill).
app_code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 8 "http://127.0.0.1:8180/login" 2>/dev/null)
case "$app_code" in
  000|"") app=down ;;
  *)      app=up   ;;      # 200 or 401 both prove the process is answering
esac

# --- signal 2: the app's own view of DNS. exec into the running container so this
#     measures exactly what the application sees and starts no new container.
#     Two samples with a 15s budget each; the tick fails only if BOTH fail, so
#     the provider path's scattered loss does not manufacture restart churn.
dns_probe() { podman exec idler-app-vpn timeout 15 getent hosts "$FEED_HOST" >/dev/null 2>&1; }
if dns_probe && dns_probe; then
  dns_app=ok
else
  dns_app=fail
fi

# --- signal 3: independent authority over stdlib DNS-over-TLS (host network)
if python3 "$HOME/.local/bin/idler-dot-check.py" "$FEED_HOST" >/dev/null 2>&1; then
  dns_auth=ok
else
  dns_auth=fail
fi

# --- signal 4: raw tunnel data path, immune to unbound's answer cache. Three
#     direct dials from the app namespace to the DoT port of the Quad9
#     secondary; the tick fails only if ALL THREE fail, so the provider path's
#     scattered packet loss never trips it. The host dials the same target as
#     the external control: if the host also cannot reach the node, record ext
#     (node outage) rather than tunnel death.
tunnel=ok
bad=0
i=0
while [ $i -lt 3 ]; do
  podman exec idler-app-vpn timeout 6 bash -c 'exec 3<>/dev/tcp/149.112.112.112/853' 2>/dev/null || bad=$(( bad + 1 ))
  i=$(( i + 1 ))
done
if [ $bad -eq 3 ]; then
  if timeout 5 bash -c 'exec 3<>/dev/tcp/149.112.112.112/853' 2>/dev/null; then
    tunnel=fail
  else
    tunnel=ext
  fi
fi

log "tick mode=$MODE app=$app($app_code) dns_app=$dns_app tunnel=$tunnel dns_auth=$dns_auth fails=$fails restarts_this_hour=$count"

# --- never thrash during an external outage
if [ "$dns_app" = fail ] && [ "$dns_auth" = fail ]; then
  if [ $(( now - last_alarm )) -gt 1800 ]; then
    log "ALARM external: neither the app namespace nor an independent DoT authority can resolve $FEED_HOST; not restarting (upstream or registry fault)"
    last_alarm=$now
    save
  else
    log "external alarm suppressed (logged <30m ago)"
  fi
  exit 0
fi

# --- count sustained failure of our own path
if [ "$MODE" = drill ]; then
  dns_app=fail
  fails=$FAIL_LIMIT
elif [ "$dns_app" = fail ] || [ "$tunnel" = fail ]; then
  fails=$(( fails + 1 ))
else
  fails=0
fi

acting=none
if [ "$app" = down ]; then
  acting=app
elif { [ "$dns_app" = fail ] || [ "$tunnel" = fail ]; } && [ "$fails" -ge "$FAIL_LIMIT" ]; then
  if [ $(( now - last )) -lt "$COOLDOWN" ]; then
    log "restart suppressed: cooldown ${COOLDOWN}s not elapsed (last=$last)"
  elif [ "$count" -ge "$MAX_HOURLY" ]; then
    log "ALARM churn cap reached: $count restarts in the current hour; manual intervention required"
  else
    acting=tunnel
  fi
fi

[ "$MODE" = check ] && acting=none

case "$acting" in
  app)
    log "ACTION: restart idler-app-vpn (app not answering)"
    if systemctl --user restart idler-app-vpn.service; then last=$now; count=$(( count + 1 )); fi
    ;;
  tunnel)
    # Both units as a pair: a container started with --network container:X keeps a
    # stale namespace if only X restarts, so the dependent unit always follows.
    log "ACTION: restart idler-vpn + idler-app-vpn after $fails consecutive DNS failures"
    if systemctl --user restart idler-vpn.service idler-app-vpn.service; then
      last=$now; count=$(( count + 1 )); fails=0
    fi
    ;;
  none)
    log "no action"
    ;;
esac

save

# --- informational only: provider-sync failures are not fixed by a restart
n401=$(podman logs --since 15m idler-app-vpn 2>&1 | grep -c "API key rejected" || true)
nto=$(podman logs --since 15m idler-app-vpn 2>&1 | grep -cE "TLS handshake timeout|context deadline exceeded|lookup ${FEED_HOST%%.*}" || true)
[ "${n401:-0}" != "0" ] && log "NOTE provider sync: $n401 x API-key-rejected in last 15m (a restart will not fix this; key/endpoint action needed)"
[ "${nto:-0}" != "0" ] && log "NOTE provider sync: $nto x timeout/lookup errors in last 15m"
exit 0
