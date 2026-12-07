#!/usr/bin/env bash
# A throwaway supervisord that runs as root on a Mac, to try Doctor's
# administrator fixes against (docs/testing.md, "Fixes that need an
# administrator"). It has its own folder, socket and service name, and never
# touches your real supervisord, Homebrew or its services.
#
#   scripts/root-trial.sh by-hand   root's supervisord, started with sudo
#                                   (Doctor: Run it as me)
#   scripts/root-trial.sh service   the same as a LaunchDaemon of its own
#                                   (Doctor: Keep it as the administrator)
#   scripts/root-trial.sh open      Visor (bin/visor, or $VISOR_BIN) on it,
#                                   with its own state folder
#   scripts/root-trial.sh status    what runs, and as whom
#   scripts/root-trial.sh down      stop everything and remove it
#
# It asks for your password through sudo. Run it yourself.
set -euo pipefail

DIR=/tmp/visor-root-trial
CONF=$DIR/supervisord.conf
LABEL=dev.getvisor.trial
PLIST=/Library/LaunchDaemons/$LABEL.plist
ROOT=$(cd "$(dirname "$0")/.." && pwd)

[[ $(uname) == Darwin ]] || { echo "This is for macOS." >&2; exit 1; }
[[ $(id -u) != 0 ]] || { echo "Run it as yourself. It uses sudo where it must." >&2; exit 1; }

supervisord=$(command -v supervisord || true)

pids() { pgrep -f "supervisord.* -c $CONF" || true; }

prepare() {
  [[ -n $supervisord ]] || { echo "supervisord isn't installed." >&2; exit 1; }
  [[ -z $(pids) ]] || { echo "It runs already. First: scripts/root-trial.sh down" >&2; exit 1; }
  mkdir -p "$DIR/conf.d"
  cat >"$CONF" <<EOF
[unix_http_server]
file=$DIR/s.sock

[supervisord]
logfile=$DIR/supervisord.log
pidfile=$DIR/supervisord.pid
childlogdir=$DIR

[rpcinterface:supervisor]
supervisor.rpcinterface_factory = supervisor.rpcinterface:make_main_rpcinterface

[supervisorctl]
serverurl=unix://$DIR/s.sock

[include]
files=$DIR/conf.d/*.ini
EOF
  # One program that needs 8 seconds to stop: launchd alone gives 5.
  printf '#!/bin/sh\ntrap "sleep 8; exit 0" TERM\nwhile :; do sleep 0.2; done\n' >"$DIR/slow.sh"
  chmod 755 "$DIR/slow.sh"
  printf '[program:slow]\ncommand=%s\nstopwaitsecs=20\n' "$DIR/slow.sh" >"$DIR/conf.d/slow.ini"
  printf '[program:other-user]\ncommand=sleep 3600\nuser=nobody\n' >"$DIR/conf.d/other-user.ini"
}

case ${1:-} in
by-hand)
  prepare
  sudo "$supervisord" -c "$CONF"
  sleep 2
  "$0" status
  ;;
service)
  prepare
  plist=$(mktemp)
  cat >"$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$LABEL</string>
<key>ProgramArguments</key><array><string>$supervisord</string><string>--nodaemon</string><string>-c</string><string>$CONF</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
</dict></plist>
EOF
  sudo install -o root -g wheel -m 644 "$plist" "$PLIST"
  rm -f "$plist"
  sudo launchctl bootstrap system "$PLIST"
  sleep 3
  "$0" status
  ;;
open)
  bin=${VISOR_BIN:-$ROOT/bin/visor}
  [[ -x $bin ]] || { echo "Build Visor first: wails3 build" >&2; exit 1; }
  VISOR_CONFIG=$CONF VISOR_STATE_DIR=$DIR/state exec "$bin"
  ;;
status)
  echo "supervisord:"
  for p in $(pids); do ps -o pid=,user=,command= -p "$p"; done
  echo "its programs:"
  ps -axo pid=,ppid=,user=,command= | grep -F "$DIR/slow.sh" | grep -v grep || echo "  none"
  ls -l "$DIR/s.sock" 2>/dev/null || true
  [[ ! -e $PLIST ]] || echo "service file: $PLIST"
  ;;
down)
  if [[ -e $PLIST ]]; then
    sudo launchctl bootout "system/$LABEL" 2>/dev/null || true
    sudo rm -f "$PLIST"
  fi
  for p in $(pids); do sudo kill "$p"; done
  for _ in $(seq 30); do [[ -z $(pids) ]] && break; sleep 1; done
  for p in $(pgrep -f "$DIR/slow.sh" || true); do sudo kill -9 "$p" 2>/dev/null || true; done
  [[ -z $(pids) ]] || { echo "Still running: $(pids)" >&2; exit 1; }
  sudo rm -rf "$DIR"
  echo "Gone: no process, no service file, no folder."
  ;;
*)
  sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
  exit 1
  ;;
esac
