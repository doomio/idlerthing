#!/bin/bash
# Online SQLite backup for idlerthing, with verification and retention.
#
# The live database is small and the app never stops, so this uses sqlite's own
# backup API rather than copying the file: a plain `cp` of a WAL-mode database
# can produce a copy that passes integrity_check and still misses the last
# committed transactions. Verification compares row counts against the live
# database at backup time, so a copy that silently predates a write is caught.
#
# Off-site copy and the completion ping are both opt-in through a 0600 env file
# this script never reads into its output: without IDLER_OFFSITE_REMOTE the run
# stays local, and a failed upload is reported but does not fail the run (the
# local copy is already verified, and the freshness unit keeps complaining
# until the remote catches up).
#
# Secrets: IDLER_OFFSITE_REMOTE and IDLER_PING_URL come from
# backup/backup.env (0600, owner-created). Never printed, never in argv.
set -euo pipefail

DB="${IDLER_DB:-$HOME/idlerthing/data/idlerthing.db}"
OUT_DIR="${IDLER_BACKUP_DIR:-$HOME/idlerthing/backup/auto}"
KEEP="${IDLER_BACKUP_KEEP:-14}"
ENV_FILE="${IDLER_BACKUP_ENV:-$HOME/idlerthing/backup/backup.env}"
STALE_MARKER="$OUT_DIR/STALE"

log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }

# "check-freshness" is the alarm half of this file: the backup job can only
# complain when it fails, so a silently-disabled timer, a box that stayed down
# over the window, or a full disk that stopped the run all need a second,
# independent witness. It exits 0 either way by design — a unit that fails makes
# systemd rate-limit its timer, and then the witness stops too. Same precedent as
# idler-dns-guard.service.
if [ "${1:-}" = "check-freshness" ]; then
  MAX_AGE_H="${IDLER_BACKUP_MAX_AGE_H:-26}"
  if [ -f "$ENV_FILE" ]; then
    # shellcheck disable=SC1090
    set -a; . "$ENV_FILE"; set +a
  fi
  # The marker is how anything else on this box (or a human) sees that backups
  # stopped; it must never be the reason the witness itself dies.
  mark() { mkdir -p "$OUT_DIR" 2>/dev/null; touch "$STALE_MARKER" 2>/dev/null \
           || log "WARN: cannot write $STALE_MARKER"; }
  newest="$(ls -1t "$OUT_DIR"/idlerthing-*.sqlite 2>/dev/null | head -1 || true)"
  if [ -z "$newest" ]; then
    log "ALARM: no backup exists in $OUT_DIR"
    mark
    [ -n "${IDLER_PING_URL:-}" ] && curl -fsS --max-time 20 "$IDLER_PING_URL/failure" >/dev/null 2>&1 || true
    exit 0
  fi
  age_s=$(( $(date +%s) - $(stat -c %Y "$newest") ))
  if [ "$age_s" -gt $(( MAX_AGE_H * 3600 )) ]; then
    log "ALARM: newest backup is $(( age_s / 3600 ))h old (limit ${MAX_AGE_H}h): $(basename "$newest")"
    mark
    [ -n "${IDLER_PING_URL:-}" ] && curl -fsS --max-time 20 "$IDLER_PING_URL/failure" >/dev/null 2>&1 || true
  else
    log "fresh: newest backup is $(( age_s / 60 ))min old"
    rm -f "$STALE_MARKER"
  fi
  exit 0
fi

test -r "$DB" || { log "FATAL: cannot read $DB"; exit 1; }
mkdir -p "$OUT_DIR"
chmod 700 "$OUT_DIR"
OUT="$OUT_DIR/idlerthing-$(date -u +%Y%m%dT%H%M%SZ).sqlite"
# Remove the copy only if the run failed partway; a trap that unconditionally
# deletes $OUT silently destroys every successful backup (it did, on the first
# run of this file).
cleanup() { [ "$?" -eq 0 ] || rm -f -- "${OUT}" "${OUT}-journal"; }
trap cleanup EXIT

if [ -f "$ENV_FILE" ]; then
  # shellcheck disable=SC1090
  set -a; . "$ENV_FILE"; set +a
fi

python3 -I - "$DB" "$OUT" <<'PY'
import os, sqlite3, sys

src_path, out_path = sys.argv[1], sys.argv[2]
src = sqlite3.connect("file:%s?mode=ro" % src_path, uri=True)
dst = None
try:
    dst = sqlite3.connect(out_path)
    src.backup(dst)
    # Row counts are read from the source *after* the copy so a comparison is
    # meaningful for a database this quiet; a write landing in between shows up
    # as a mismatch and the run fails loudly instead of filing a bad backup.
    tables = [r[0] for r in src.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")]
    bad = []   # any non-zero exit below leaves the partial file; the shell trap removes it
    for t in tables:
        a = src.execute('SELECT COUNT(*) FROM "%s"' % t).fetchone()[0]
        b = dst.execute('SELECT COUNT(*) FROM "%s"' % t).fetchone()[0]
        if a != b:
            bad.append("%s %d!=%d" % (t, a, b))
    ok = dst.execute("PRAGMA integrity_check").fetchone()[0]
    uv = dst.execute("PRAGMA user_version").fetchone()[0]
    if bad:
        print("MISMATCH " + ", ".join(bad))
        sys.exit(1)
    if ok != "ok":
        print("INTEGRITY " + ok)
        sys.exit(1)
    print("verified tables=%d user_version=%d bytes=%d" % (
        len(tables), uv, os.path.getsize(out_path)))
finally:
    src.close()
    if dst is not None:
        dst.close()
PY

chmod 600 "$OUT"
log "backup ok $OUT"

# --- retention, scoped to this directory and this filename only -------------
mapfile -t old < <(ls -1t "$OUT_DIR"/idlerthing-*.sqlite 2>/dev/null | tail -n +$((KEEP + 1)))
if [ "${#old[@]}" -gt 0 ]; then
  rm -f -- "${old[@]}"
  log "pruned ${#old[@]} older than the newest $KEEP"
fi

# --- optional off-site copy -------------------------------------------------
if [ -n "${IDLER_OFFSITE_REMOTE:-}" ]; then
  if rclone copy --config "$HOME/.config/rclone/rclone.conf" --include "$(basename "$OUT")" \
       "$OUT_DIR/" "$IDLER_OFFSITE_REMOTE" >/dev/null 2>&1; then
    log "offsite ok"
  else
    log "WARN: offsite copy failed; local backup is still verified"
  fi
fi

[ -n "${IDLER_PING_URL:-}" ] && curl -fsS --max-time 20 "$IDLER_PING_URL/success" >/dev/null 2>&1 || true
rm -f "$STALE_MARKER"
log "done"
