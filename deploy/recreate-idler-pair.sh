#!/bin/bash
# Recreate the idler-vpn (gluetun) + idler-app-vpn (app) pair on dedirock.
# 2026-12-05 revision — proven flags from the Dec-4 recreate:
#   pasta:-t,127.0.0.1/8180 (loopback publish only; wildcard collides with the
#   netbird socket and would expose 8180 publicly; -T binds inside the netns)
#   --security-opt label=disable (SELinux MCS containers cannot read
#   container_file_t:s0:c547,c919 mounts or open /dev/net/tun on this
#   Enforcing host; same precedent as dozzle-socket-proxy)
#   vpn must be STARTED before the app is created (container:<vpn> netns)
#   DEPENDENT REMOVAL ORDER: app first, then vpn (netns dependency)
# 2026-12-05 env corrections (in env-vpn-20261205-fixed.txt):
#   DOT_PROVIDERS=quad9 — owner requirement; cloudflare is BLOCKED from this
#     exit IP (1.1.1.1:853/:443 refused; 9.9.9.9:853 open) so its DoT dials
#     only add failure latency
#   HEALTH_TARGET_ADDRESS=8.8.8.8:443 — the cloudflare target is blocked from
#     this exit, which caused a ~7.5/min restart storm for 6+ weeks (pure
#     healthcheck false positive; tunnel data path was never lossy)
# Secrets stay on-host in 0600 env files; never printed, never in argv.
set -euo pipefail

BIN=/home/deploy/idlerthing/idlerthing-932deee
BK=/home/deploy/idlerthing/backup
VPN_ENV=$BK/env-vpn-20261205-fixed.txt
APP_ENV=/home/deploy/idlerthing/backup/env-app-20261205-rotated.txt
VPN_IMG=docker.io/qmcgaw/gluetun@sha256:8ec31c4b83e1f3173d43728f78a4a7ad45237fef366a4b5461e5aee93f517fba
APP_IMG=docker.io/library/ubuntu@sha256:a2d43bffc46670d7108bb3c0468c67c5557c4c92e83e1e34cbff1322ad1b94dc

test -x "$BIN" || { echo "missing $BIN"; exit 1; }
test -f "$VPN_ENV" || { echo "missing $VPN_ENV"; exit 1; }
test -f "$APP_ENV" || { echo "missing $APP_ENV"; exit 1; }
systemctl --user is-active idler-dns-guard.timer >/dev/null 2>&1 && systemctl --user stop idler-dns-guard.timer

systemctl --user stop idler-app-vpn.service idler-vpn.service
sleep 2
podman rm -f idler-app-vpn >/dev/null 2>&1 || true
podman rm -f idler-vpn >/dev/null 2>&1 || true

podman create --name idler-vpn --hostname idler-vpn \
  --cap-add CAP_NET_ADMIN --device /dev/net/tun \
  --network pasta:-t,127.0.0.1/8180 \
  --security-opt label=disable \
  --env-file "$VPN_ENV" \
  -v /home/deploy/idlerthing/vpn/wg0.conf:/run/secrets/wg0.conf \
  "$VPN_IMG" >/dev/null
systemctl --user start idler-vpn.service
# gluetun's DNS-over-TLS resolver comes up later than the tunnel: on 2026-12-25
# the app started 6s in, could not resolve its OIDC issuer, exited fatal, and
# only recovered on systemd's next restart ~2 minutes later. Wait for a real
# answer instead of a fixed sleep; if it never arrives, start the app anyway
# (Restart=always still retries) but say so.
DNS_READY=0
for _ in $(seq 1 30); do
  if timeout 6 podman exec idler-vpn getent hosts one.one.one.one >/dev/null 2>&1; then
    DNS_READY=1
    break
  fi
  sleep 3
done
if [ "$DNS_READY" = 1 ]; then
  echo "tunnel dns ready"
else
  echo "WARNING: tunnel dns never resolved; starting the app regardless" >&2
fi
podman create --name idler-app-vpn \
  --network container:idler-vpn \
  --security-opt label=disable \
  --env-file "$APP_ENV" \
  -v /home/deploy/idlerthing:/app \
  -v /home/deploy/idlerthing/data:/app/data \
  -v /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem:/etc/ssl/certs/ca-certificates.crt \
  "$APP_IMG" "/app/$(basename "$BIN")" >/dev/null
systemctl --user start idler-app-vpn.service
sleep 3
systemctl --user is-active idler-vpn.service idler-app-vpn.service
systemctl --user start idler-dns-guard.timer
