#!/usr/bin/env bash
# One-command Mantik install: long-running Compose service + `mantik` CLI on PATH.
#
# From a checkout (builds from source, extracts the CLI from the built image):
#   ./scripts/install.sh
# From a published release image (no source or Go toolchain required):
#   MANTIK_IMAGE=ghcr.io/subculture-collective/mantik:v0.1.0 ./scripts/install.sh
#
# Idempotent: re-running upgrades the service and never overwrites an
# existing .env (secrets) or the database volume. An existing database
# volume keeps the password it was initialized with; when adopting such a
# volume (or choosing secrets yourself), pass POSTGRES_PASSWORD=... and/or
# MANTIK_API_TOKEN=... in the environment.
set -euo pipefail
umask 077

STATE_DIR="${MANTIK_STATE_DIR:-$HOME/.local/state/mantik-deploy}"
PREFIX="${PREFIX:-$HOME/.local}"
IMAGE="${MANTIK_IMAGE:-}"
# Compose project name; override to run a second isolated install (tests,
# previews) side by side without adopting the main stack's containers/volume.
PROJECT_NAME="${COMPOSE_PROJECT_NAME:-mantik-dev}"
PORT="${MANTIK_PORT:-40880}"
PGPORT="${POSTGRES_PORT:-45432}"
export MANTIK_PORT="$PORT" POSTGRES_PORT="$PGPORT"

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(dirname "$script_dir")"
src="${MANTIK_SRC:-$repo_root}"

command -v docker >/dev/null || { echo "install: docker is required" >&2; exit 1; }
docker compose version >/dev/null 2>&1 || { echo "install: docker compose v2 is required" >&2; exit 1; }

mkdir -p "$STATE_DIR" "$PREFIX/bin"
cd "$STATE_DIR"

# --- configuration (generated once, never overwritten) ---
if [ ! -f .env ]; then
  umask 077
  # Assign before writing: a missing or failing openssl stops the script here
  # instead of leaving an .env with empty secrets.
  db_password="${POSTGRES_PASSWORD:-$(openssl rand -hex 24)}"
  api_token="${MANTIK_API_TOKEN:-$(openssl rand -hex 32)}"
  {
    printf 'POSTGRES_PASSWORD=%s\n' "$db_password"
    printf 'POSTGRES_PORT=%s\n' "$PGPORT"
    printf 'MANTIK_PORT=%s\n' "$PORT"
    printf 'MANTIK_API_TOKEN=%s\n' "$api_token"
    printf 'MANTIK_TIMER_INTERVAL=1s\n'
  } > .env
  chmod 600 .env
  echo "install: wrote $STATE_DIR/.env (mode 0600)"
fi
set -a; . ./.env; set +a
PORT="${MANTIK_PORT:-$PORT}" # an existing .env wins, as it does for Compose

# --- compose file (pinned by image digest in release mode) ---
if [ -n "$IMAGE" ]; then
  cat > docker-compose.yml <<EOF
name: $PROJECT_NAME
services:
  postgres:
    image: postgres:17
    restart: unless-stopped
    environment:
      POSTGRES_DB: mantik
      POSTGRES_USER: mantik
      POSTGRES_PASSWORD: \${POSTGRES_PASSWORD}
    ports:
      - "127.0.0.1:\${POSTGRES_PORT:-45432}:5432"
    volumes:
      - postgres-data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U mantik -d mantik"]
      interval: 2s
      timeout: 5s
      retries: 15
  mantik:
    image: $IMAGE
    restart: unless-stopped
    command: ["serve", "--listen", "0.0.0.0:40880"]
    environment:
      DATABASE_URL: postgres://mantik:\${POSTGRES_PASSWORD}@postgres:5432/mantik?sslmode=disable
      MANTIK_API_TOKEN: \${MANTIK_API_TOKEN}
      MANTIK_TIMER_INTERVAL: \${MANTIK_TIMER_INTERVAL:-1s}
    ports:
      - "127.0.0.1:\${MANTIK_PORT:-40880}:40880"
    depends_on:
      postgres:
        condition: service_healthy
    init: true
    read_only: true
    security_opt:
      - no-new-privileges:true
    cap_drop: [ALL]
volumes:
  postgres-data:
EOF
  echo "install: using release image $IMAGE"
  # Skip the pull when the exact image is already local (e.g. loaded from a
  # release image tarball); a digest-pinned reference cannot be stale.
  if docker image inspect "$IMAGE" >/dev/null 2>&1; then
    echo "install: image already present locally, skipping pull"
  else
    docker compose pull -q
  fi
  docker compose up -d
  service_image="$IMAGE"
else
  [ -f "$src/Dockerfile" ] || { echo "install: no source checkout at $src (set MANTIK_SRC or MANTIK_IMAGE)" >&2; exit 1; }
  cat > docker-compose.yml <<EOF
name: $PROJECT_NAME
services:
  postgres:
    image: postgres:17
    restart: unless-stopped
    environment:
      POSTGRES_DB: mantik
      POSTGRES_USER: mantik
      POSTGRES_PASSWORD: \${POSTGRES_PASSWORD}
    ports:
      - "127.0.0.1:\${POSTGRES_PORT:-45432}:5432"
    volumes:
      - postgres-data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U mantik -d mantik"]
      interval: 2s
      timeout: 5s
      retries: 15
  mantik:
    build:
      context: $src
    restart: unless-stopped
    command: ["serve", "--listen", "0.0.0.0:40880"]
    environment:
      DATABASE_URL: postgres://mantik:\${POSTGRES_PASSWORD}@postgres:5432/mantik?sslmode=disable
      MANTIK_API_TOKEN: \${MANTIK_API_TOKEN}
      MANTIK_TIMER_INTERVAL: \${MANTIK_TIMER_INTERVAL:-1s}
    ports:
      - "127.0.0.1:\${MANTIK_PORT:-40880}:40880"
    depends_on:
      postgres:
        condition: service_healthy
    init: true
    read_only: true
    security_opt:
      - no-new-privileges:true
    cap_drop: [ALL]
volumes:
  postgres-data:
EOF
  echo "install: building service image from $src"
  docker compose up -d --build
  service_image="$(docker compose images -q mantik | head -1)"
fi

# --- CLI on PATH (copied out of the service image; no Go needed) ---
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cid="$(docker create "$service_image")"
docker cp "$cid:/app/mantik" "$tmp/mantik"
docker rm -f "$cid" >/dev/null
install -m 0755 "$tmp/mantik" "$PREFIX/bin/mantik"
echo "install: CLI installed at $PREFIX/bin/mantik"

# --- wait for health ---
for _ in $(seq 1 60); do
  if curl -fsS -m 3 "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
    echo "install: service healthy at http://127.0.0.1:$PORT"
    cat <<EOF

Done. Supervise it with:

  export MANTIK_API_TOKEN="\$(sed -n 's/^MANTIK_API_TOKEN=//p' "$STATE_DIR/.env")"
  mantik            # supervision TUI (or: mantik tui)

State lives in $STATE_DIR (.env mode 0600, database in the ${PROJECT_NAME}_postgres-data volume).
Logs: docker compose -f "$STATE_DIR/docker-compose.yml" logs -f
Stop: docker compose -f "$STATE_DIR/docker-compose.yml" down
EOF
    exit 0
  fi
  sleep 2
done
echo "install: service did not become healthy; see docker compose logs in $STATE_DIR" >&2
exit 1
