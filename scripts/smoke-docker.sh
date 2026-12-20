#!/usr/bin/env bash
set -euo pipefail

image="${1:-simply-finance:local}"
port="${TEST_PORT:-47834}"
prefix="simply-finance-smoke-$$"
temporary="$(mktemp -d)"
source_volume="$prefix-source"
restore_volume="$prefix-restore"
container="$prefix-app"
restored="$prefix-restored"
backup_dir="$temporary/backups"
cleanup() {
  docker rm -f "$container" "$restored" >/dev/null 2>&1 || true
  docker volume rm "$source_volume" "$restore_volume" >/dev/null 2>&1 || true
  rm -rf "$temporary"
}
trap cleanup EXIT
if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
  echo "Test port $port is occupied. Set TEST_PORT to a free port." >&2
  exit 1
fi
hash="$(printf %s test-household-password | docker run --rm -i "$image" hash-password)"
users="[{\"email\":\"test@example.test\",\"password_hash\":\"$hash\",\"name\":\"Synthetic test\"}]"
docker run --rm "$image" mcp-token --name smoke --email test@example.test >"$temporary/issued"
token="$(grep '^sfmcp_' "$temporary/issued")"
grep '^MCP_TOKENS_JSON=' "$temporary/issued" >"$temporary/with-token.env"
: >"$temporary/without-token.env"
docker volume create "$source_volume" >/dev/null
docker volume create "$restore_volume" >/dev/null
mkdir -m 700 "$backup_dir"
docker run --rm -v "$source_volume:/data" "$image" migrate
docker run --rm -v "$source_volume:/data" "$image" seed
docker run --rm -v "$source_volume:/data" "$image" migrate
docker run --rm -v "$source_volume:/data" "$image" seed
start() {
  local trusted_proxies="${4:-}"
  docker run -d --name "$1" -p "127.0.0.1:$port:47831" \
    -e "AUTH_USERS_JSON=$users" -e "APP_ORIGIN=http://127.0.0.1:$port" -e ALLOW_INSECURE_COOKIES=true \
    -e "TRUSTED_PROXY_CIDRS=$trusted_proxies" \
    --env-file "$3" -v "$2:/data" "$image" >/dev/null
}
mcp() {
  local tool="${1:-list_wallets}" arguments="${2:-}"
  if [ -z "$arguments" ]; then arguments='{}'; fi
  curl -sS -w '\n%{http_code}' -H "Authorization: Bearer $token" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    --data "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$tool\",\"arguments\":$arguments}}" "http://127.0.0.1:$port/mcp"
}
mcp_record_id() {
  mcp "$1" "$2" | python3 -c 'import json,sys; body,status=sys.stdin.read().rsplit("\n",1); assert status=="200",status; result=json.loads(body)["result"]; assert not result.get("isError"),result; print(result["structuredContent"]["id"])'
}
balances() {
  request GET /wallets read | python3 -c 'import json,sys; print(*sorted(w["name"]+"="+w["balance"] for w in json.load(sys.stdin)),sep=",")'
}
ready() {
  for _ in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  echo "Container did not become ready" >&2
  exit 1
}
request() {
  curl -fsS -b "$temporary/cookies" -c "$temporary/cookies" \
    -H 'Content-Type: application/json' -H 'X-CSRF-Protection: 1' \
    -H "Idempotency-Key: $3" -X "$1" "http://127.0.0.1:$port/api/v1$2" ${4:+--data "$4"}
}
login_status_from() {
  curl -sS -o /dev/null -w '%{http_code}' -H "X-Forwarded-For: $1" \
    -H 'Content-Type: application/json' -H 'X-CSRF-Protection: 1' \
    -X POST "http://127.0.0.1:$port/api/v1/login" --data "{\"email\":\"$2\",\"password\":\"$3\"}"
}
start "$container" "$source_volume" "$temporary/with-token.env"
ready
gateway="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$container")"
test -n "$gateway"
test "$(docker exec "$container" id -u)" = 10001
curl -fsS "http://127.0.0.1:$port/" | grep -q 'Simply Finance'
# A refreshed page URL must load the app from the built image, while a missing asset stays 404.
curl -fsS "http://127.0.0.1:$port/wallets" | grep -q 'Simply Finance'
curl -fsS "http://127.0.0.1:$port/wallets/" | grep -q 'Simply Finance'
test "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/assets/missing.js")" = 404
request POST /login login '{"email":"test@example.test","password":"test-household-password"}' >/dev/null
wallet="$(request POST /wallets wallet '{"name":"Backup test","type":"physical","opening_balance":"1000"}')"
wallet_id="$(printf %s "$wallet" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
request POST /transactions expense "{\"kind\":\"expense\",\"wallet_id\":\"$wallet_id\",\"amount\":\"125.50\",\"date\":\"2026-09-14\"}" >/dev/null
request GET /wallets read | grep -q '874.50'
listed="$(mcp)"
test "$(tail -n 1 <<<"$listed")" = 200
grep -q '874.50' <<<"$listed"
request POST /wallets savings '{"name":"Savings test","type":"bank"}' >/dev/null
expense='{"amount":"24.50","wallet":"backup TEST","note":"synthetic note","request_id":"6f1c1a52-3b0e-4d3c-8a55-0d8f4c1b7e21"}'
expense_id="$(mcp_record_id add_expense "$expense")"
mcp_record_id record_transfer '{"amount":"100","from_wallet":"Backup test","to_wallet":"Savings test","request_id":"b1f0f0de-9d0e-4f7c-8f5b-2f6f3a1c9d42"}' >/dev/null
test "$(mcp_record_id add_expense "$expense")" = "$expense_id"
test "$(balances)" = 'Backup test=750.00,Savings test=100.00'
grep -q "$expense_id" <<<"$(mcp list_records '{"kind":"expense"}')"
correction="{\"id\":\"$expense_id\",\"version\":1,\"amount\":\"20\",\"request_id\":\"c7a4c0de-1f2b-4d3c-9a55-3e8f4c1b7e33\"}"
for _ in 1 2; do test "$(mcp_record_id correct_record "$correction")" = "$expense_id"; done
test "$(balances)" = 'Backup test=754.50,Savings test=100.00'
test "$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$port/mcp")" = 401
docker logs "$container" 2>&1 | grep 'mcp tool call' | grep 'token=smoke' | grep 'result=ok' >/dev/null
if docker logs "$container" 2>&1 | grep -F "$token" >/dev/null; then
  echo 'The container log holds an MCP token.' >&2
  exit 1
fi
if docker logs "$container" 2>&1 | grep -E 'synthetic note|Backup test|backup TEST|Savings test' >/dev/null; then
  echo 'The container log holds a note or a wallet name from a tool call.' >&2
  exit 1
fi
docker restart "$container" >/dev/null
ready
test "$(mcp_record_id add_expense "$expense")" = "$expense_id"
test "$(balances)" = 'Backup test=754.50,Savings test=100.00'
docker run --rm -v "$source_volume:/data" -v "$backup_dir:/backups" "$image" backup --destination /backups >/dev/null
backup_file="$(find "$backup_dir" -maxdepth 1 -type f -name 'simply-finance-*.sqlite' -print -quit)"
test -n "$backup_file"
docker run --rm -v "$backup_file:/backup/finance.sqlite:ro" "$image" verify-backup --database /backup/finance.sqlite >/dev/null
docker stop "$container" >/dev/null
docker run --rm --user 0 --entrypoint /bin/sh -v "$backup_file:/restore/finance.sqlite:ro" -v "$restore_volume:/data" "$image" -c 'set -eu; test -z "$(find /data -mindepth 1 -maxdepth 1 -print -quit)"; cp /restore/finance.sqlite /data/finance.sqlite; chown 10001:10001 /data/finance.sqlite; chmod 600 /data/finance.sqlite'
start "$restored" "$restore_volume" "$temporary/without-token.env" "$gateway"
ready
if request GET /wallets old-session >/dev/null 2>&1; then
  echo 'Restored backup unexpectedly retained a login session.' >&2
  exit 1
fi
request POST /login restored-login '{"email":"test@example.test","password":"test-household-password"}' >/dev/null
test "$(balances)" = 'Backup test=754.50,Savings test=100.00'
test "$(mcp | tail -n 1)" = 404
limited_status=''
for attempt in $(seq 1 40); do
  limited_status="$(login_status_from 203.0.113.9 "guess$attempt@example.test" wrong-household-password)"
  if [ "$limited_status" != 401 ]; then break; fi
done
if [ "$limited_status" != 429 ]; then
  echo "Repeated failed logins from one forwarded client ended in $limited_status instead of 429." >&2
  exit 1
fi
other_status="$(login_status_from 198.51.100.7 test@example.test test-household-password)"
if [ "$other_status" != 200 ]; then
  echo "Another client behind the trusted gateway $gateway got $other_status instead of signing in." >&2
  exit 1
fi
echo 'PASS: non-root container, frontend, authenticated writes, MCP token, reads, writes, a correction, and retries that apply once, no MCP without tokens, restart persistence, live backup, session scrubbing, fresh-volume restore, and per-client login limits behind the Docker gateway.'
