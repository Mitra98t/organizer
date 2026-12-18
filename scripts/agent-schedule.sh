#!/bin/sh
# The bots' agent (org agent run, cli/lib/cmd-agent.js) as a macOS service: it starts at login, restarts if it stops,
# and answers in the chat through Claude Code with the tokens saved by org agent add; it also runs the bots' scheduled
# tasks (Agents → Tasks in the app) at their time, with this computer's clock.
#   scripts/agent-schedule.sh on    starts it (and at every login)
#     ORG_AGENT_MAX_PER_HOUR, ORG_AGENT_MODEL, ORG_AGENT_EFFORT: the limit, and the model and effort of the bots
#     without one chosen in the app (make agent-on MAX= MODEL= EFFORT=)
#   scripts/agent-schedule.sh off   stops it
#   scripts/agent-schedule.sh log   the last lines of its log
set -eu
cd "$(dirname "$0")/.."
DIR=$(pwd)
AGENT=local.organizer.agent
PLIST="$HOME/Library/LaunchAgents/$AGENT.plist"
LOG="$HOME/Library/Logs/organizer-agent.log"

case "${1:-}" in
on)
  if [ "$(uname)" != Darwin ]; then
    echo "Not macOS: run it with your service manager, e.g. in a systemd user unit:"
    echo "  ExecStart=$(command -v node) $DIR/cli/bin/org.js agent run"
    exit 0
  fi
  node=$(command -v node) || { echo "Node is not installed (Node 22 is needed)."; exit 1; }
  # Without Claude Code it only keeps the connected folders (org files): the bots answer through it.
  claude=$(command -v claude) || { echo "Claude Code (claude) is not installed: the bots cannot answer, only the connected folders work."; claude=$node; }
  mkdir -p "$HOME/Library/LaunchAgents" "$HOME/Library/Logs"
  cat > "$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$AGENT</string>
  <key>ProgramArguments</key>
  <array><string>$node</string><string>--disable-warning=ExperimentalWarning</string><string>$DIR/cli/bin/org.js</string><string>agent</string><string>run</string></array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>$(dirname "$node"):$(dirname "$claude"):/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    <key>ORG_LANG</key><string>${ORG_LANG:-it}</string>
    <key>ORG_AGENT_MAX_PER_HOUR</key><string>${ORG_AGENT_MAX_PER_HOUR:-200}</string>
    <key>ORG_AGENT_MODEL</key><string>${ORG_AGENT_MODEL:-}</string>
    <key>ORG_AGENT_EFFORT</key><string>${ORG_AGENT_EFFORT:-}</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>StandardOutPath</key><string>$LOG</string>
  <key>StandardErrorPath</key><string>$LOG</string>
</dict>
</plist>
EOF
  # bootout returns before the old agent has stopped: bootstrapping at once fails with "5: Input/output error".
  launchctl bootout "gui/$(id -u)/$AGENT" 2>/dev/null || true
  i=0
  while launchctl print "gui/$(id -u)/$AGENT" >/dev/null 2>&1 && [ $i -lt 20 ]; do sleep 0.5; i=$((i + 1)); done
  launchctl bootstrap "gui/$(id -u)" "$PLIST" 2>/dev/null || { sleep 2; launchctl bootstrap "gui/$(id -u)" "$PLIST"; }
  echo "Bots' agent on: it answers when the bots are mentioned, at most ${ORG_AGENT_MAX_PER_HOUR:-200} times an hour per bot, \
with model ${ORG_AGENT_MODEL:-default} and effort ${ORG_AGENT_EFFORT:-default} where the app chooses none. Log: $LOG"
  ;;
off)
  launchctl bootout "gui/$(id -u)/$AGENT" 2>/dev/null || true
  [ -f "$PLIST" ] && rm -- "$PLIST"
  echo "Bots' agent off."
  ;;
log)
  tail -n 30 "$LOG" 2>/dev/null || echo "The agent has not written anything yet."
  ;;
*)
  echo "Usage: $0 on|off|log"
  exit 1
  ;;
esac
