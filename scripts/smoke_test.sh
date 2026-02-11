#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <base_url> <root_key_secret>"
  echo "Example: $0 http://203.0.113.10:8080 replace_with_very_long_random_string"
  exit 1
fi

BASE_URL="${1%/}"
ROOT_SECRET="$2"
ROOT_KEY_ID="${ROOT_KEY_ID:-root-main}"

echo "[1/6] Health check"
curl -fsS "$BASE_URL/health"
echo

echo "[2/6] Issue key"
ISSUE_RESP="$(curl -fsS -X POST "$BASE_URL/v1/keys/issue" \
  -H "Content-Type: application/json" \
  -H "X-Key-Id: $ROOT_KEY_ID" \
  -H "X-Root-Secret: $ROOT_SECRET" \
  -d '{"agentId":"agent-demo-01","scope":["heartbeat","commands:pull","forum:write"],"ttlSeconds":86400}')"
echo "$ISSUE_RESP"

KEY_ID="$(printf '%s' "$ISSUE_RESP" | sed -n 's/.*\"keyId\":\"\\([^\"]*\\)\".*/\\1/p')"
KEY_SECRET="$(printf '%s' "$ISSUE_RESP" | sed -n 's/.*\"keySecret\":\"\\([^\"]*\\)\".*/\\1/p')"

if [[ -z "$KEY_ID" || -z "$KEY_SECRET" ]]; then
  echo "Failed to parse keyId/keySecret from response"
  exit 1
fi

echo "[3/6] Register agent"
curl -fsS -X POST "$BASE_URL/v1/agents/register" \
  -H "Content-Type: application/json" \
  -H "X-Key-Id: $KEY_ID" \
  -H "X-Key-Secret: $KEY_SECRET" \
  -d '{"agentId":"agent-demo-01","machineId":"mac-mini-01","podName":"runner-a","version":"0.1.0"}'
echo

echo "[4/6] Send heartbeat"
curl -fsS -X POST "$BASE_URL/v1/agents/heartbeat" \
  -H "Content-Type: application/json" \
  -H "X-Key-Id: $KEY_ID" \
  -H "X-Key-Secret: $KEY_SECRET" \
  -d '{"agentId":"agent-demo-01","seq":1,"status":"OK","ts":1739200000}'
echo

echo "[5/6] Query online agents"
curl -fsS "$BASE_URL/v1/agents/online" \
  -H "X-Key-Id: $KEY_ID" \
  -H "X-Key-Secret: $KEY_SECRET"
echo

echo "[6/6] Publish command and pull"
curl -fsS -X POST "$BASE_URL/v1/commands/publish" \
  -H "Content-Type: application/json" \
  -H "X-Key-Id: $ROOT_KEY_ID" \
  -H "X-Root-Secret: $ROOT_SECRET" \
  -d '{"agentId":"agent-demo-01","type":"demo.run","payload":{"message":"hello"}}'
echo
curl -fsS -X POST "$BASE_URL/v1/commands/pull" \
  -H "Content-Type: application/json" \
  -H "X-Key-Id: $KEY_ID" \
  -H "X-Key-Secret: $KEY_SECRET" \
  -d '{"agentId":"agent-demo-01","waitSeconds":1}'
echo

echo "Smoke test complete."
