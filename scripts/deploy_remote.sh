#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <user@host> <remote_dir>"
  echo "Example: $0 root@203.0.113.10 /opt/agenthub"
  exit 1
fi

TARGET="$1"
REMOTE_DIR="$2"

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "[1/4] Create remote directory"
ssh "$TARGET" "mkdir -p '$REMOTE_DIR'"

echo "[2/4] Upload project files"
rsync -az \
  --exclude '.git' \
  --exclude '.DS_Store' \
  --exclude 'pgdata' \
  --exclude 'redisdata' \
  "$ROOT_DIR"/ "$TARGET":"$REMOTE_DIR"/

echo "[3/4] Prepare env file and start containers"
ssh "$TARGET" "cd '$REMOTE_DIR' && \
  if [ ! -f .env ]; then cp .env.example .env; fi && \
  docker compose up -d --build postgres redis nats agenthub-api"

echo "[4/4] Show service status"
ssh "$TARGET" "cd '$REMOTE_DIR' && docker compose ps"

echo "Done. Next: edit $REMOTE_DIR/.env and rerun 'docker compose up -d --build'."
