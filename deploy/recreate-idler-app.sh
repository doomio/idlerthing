#!/bin/bash
# Recreate ONLY the idler-app-vpn container against a different binary, leaving
# idler-vpn (gluetun) and its network namespace running. Use this for a code
# bump; use recreate-idler-pair.sh when the tunnel itself, its image, or its env
# changes.
#
# Why not the pair script for a code bump: recreate-idler-pair.sh stops the
# tunnel too, so every binary bump pays for the whole gluetun startup — WireGuard
# handshake, block-list fetch, DNS-over-TLS warm-up. That is the window the
# 2026-12-25 cutover lost 2m18s to. Here the tunnel never goes down, so the
# public path (host pasta forward → app on 127.0.0.1:8180) only blinks for the
# few seconds the app process is restarting.
#
# The app container's command bakes in the binary path, so swapping a binary
# REQUIRES recreating the container — `systemctl restart` alone would keep
# running the old file. Flags are copied from recreate-idler-pair.sh and must
# stay in sync with it: --network container:idler-vpn, label=disable, the /app
# and /app/data mounts and the host CA bundle.
#
# Usage: recreate-idler-app.sh /home/deploy/idlerthing/idlerthing-<sha>
set -euo pipefail

BIN="${1:?usage: recreate-idler-app.sh /home/deploy/idlerthing/idlerthing-<sha>}"
APP_ENV=/home/deploy/idlerthing/backup/env-app-20261205-rotated.txt
APP_IMG=docker.io/library/ubuntu@sha256:a2d43bffc46670d7108bb3c0468c67c5557c4c92e83e1e34cbff1322ad1b94dc

test -x "$BIN" || { echo "missing or not executable: $BIN"; exit 1; }
test -f "$APP_ENV" || { echo "missing $APP_ENV"; exit 1; }
case "$BIN" in
  /home/deploy/idlerthing/*) ;;
  *) echo "$BIN must live under /home/deploy/idlerthing (that is /app)"; exit 1 ;;
esac
# Without this the app can exit fatal on OIDC discovery exactly like the
# 2026-12-25 cutover, and Restart=always turns it into a minutes-long 502.
timeout 6 podman exec idler-vpn getent hosts one.one.one.one >/dev/null 2>&1 || {
  echo "tunnel dns is not answering; use recreate-idler-pair.sh instead" >&2
  exit 1
}

# The guard restarts the pair when it sees the app down; give it no window.
systemctl --user is-active idler-dns-guard.timer >/dev/null 2>&1 && systemctl --user stop idler-dns-guard.timer

systemctl --user stop idler-app-vpn.service
podman rm -f idler-app-vpn >/dev/null 2>&1 || true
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
echo "recreated idler-app-vpn against $(basename "$BIN")"
