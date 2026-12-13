#!/usr/bin/env bash
# Update a host that runs Mantik from this checkout:
#   make update
#
# 1. Pull the checkout's branch (fast-forward only).
# 2. Back up the database, when mantik-backup.service is installed.
# 3. Rebuild and restart the service and install the CLI (scripts/install.sh).
# 4. Restart the running host units that run the CLI, so they use the new one.
#
# Step 4 restarts the supervisor and its quote watchers, so run this outside
# market hours. It does not install changed unit files from scripts/systemd/.
set -euo pipefail

# The whole script sits in main so bash has read all of it before `git pull`
# can change this file.
main() {
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  git pull --ff-only

  # The service migrates the database as it starts, and an older binary
  # refuses a newer schema. `start` waits for the oneshot backup, and a failed
  # backup stops the update here.
  if installed mantik-backup.service; then
    systemctl --user start mantik-backup.service
  fi

  ./scripts/install.sh

  # Running units keep the old binary until they restart; try-restart leaves
  # stopped ones stopped. Runs started from the web app end when it restarts.
  local units=() unit
  for unit in mantik-web mantik-supervisor mantik-safety-quotes mantik-follow-quotes \
    mantik-feed-collector mantik-trial-supervisor mantik-trial-safety-quotes; do
    if installed "$unit.service"; then units+=("$unit.service"); fi
  done
  if [ "${#units[@]}" -gt 0 ]; then
    systemctl --user try-restart "${units[@]}"
    echo "update: restarted whichever of these were running: ${units[*]}"
  fi
}

installed() { command -v systemctl >/dev/null && systemctl --user cat "$1" >/dev/null 2>&1; }

main "$@"; exit
