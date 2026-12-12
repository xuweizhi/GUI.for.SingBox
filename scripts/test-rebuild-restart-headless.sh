#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT_PATH="$ROOT_DIR/scripts/rebuild-restart-headless.sh"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

FAKE_BIN="$TMP_DIR/bin"
mkdir -p "$FAKE_BIN"

cat >"$FAKE_BIN/pnpm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
exit 0
EOF

cat >"$FAKE_BIN/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "build" ]]; then
  printf 'go build ok: %s\n' "$*"
  exit 0
fi
printf 'unexpected go invocation: %s\n' "$*" >&2
exit 1
EOF

cat >"$FAKE_BIN/sudo" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
exec "$@"
EOF

cat >"$FAKE_BIN/systemctl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
exit 0
EOF

chmod +x "$FAKE_BIN/pnpm" "$FAKE_BIN/go" "$FAKE_BIN/sudo" "$FAKE_BIN/systemctl"

OUTPUT=$(PATH="$FAKE_BIN:$PATH" "$SCRIPT_PATH" --no-install 2>&1)

if [[ "$OUTPUT" != *"go build ok: build -trimpath -ldflags=-s -w -X guiforcores/bridge.AppVersion="* ]]; then
  printf 'expected a plain Go headless build, got:\n%s\n' "$OUTPUT" >&2
  exit 1
fi

printf 'PASS: rebuild-restart-headless uses the plain Go build\n'

cat >"$FAKE_BIN/curl" <<'CURL'
#!/usr/bin/env bash
set -euo pipefail
[[ "${!#}" == "http://127.0.0.1:19080/__webui/healthz" ]]
echo check >> "$HEALTH_CHECKS"
printf '%s' "$HEALTH_RESPONSE"
CURL
printf '#!/usr/bin/env bash\nexit 0\n' >"$FAKE_BIN/sleep"
chmod +x "$FAKE_BIN/curl" "$FAKE_BIN/sleep"
export HEALTH_CHECKS="$TMP_DIR/checks"
export WEBUI_HEALTH_URL="http://127.0.0.1:19080/__webui/healthz"
export PATH="$FAKE_BIN:$PATH"
HEALTH_RESPONSE='{"status":"ok"}' "$SCRIPT_PATH" --restart-only
[[ $(wc -l < "$HEALTH_CHECKS") == 1 ]]
: >"$HEALTH_CHECKS"
if HEALTH_RESPONSE='<html/>' "$SCRIPT_PATH" --restart-only 2>"$TMP_DIR/error"; then
  printf 'unexpected successful health check for SPA fallback\n' >&2
  exit 1
fi
[[ $(wc -l < "$HEALTH_CHECKS") == 15 ]]
grep -q 'health check timed out' "$TMP_DIR/error"
printf 'PASS: explicit WebUI health probe rejects the SPA fallback within 15 attempts\n'
