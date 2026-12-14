#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

# Keep the fake build, service and rollback entirely inside the fixture.
mkdir -p "$TMP_DIR/project/scripts" "$TMP_DIR/project/frontend" "$TMP_DIR/install"
SCRIPT_PATH="$TMP_DIR/project/scripts/rebuild-restart-headless.sh"
sed "s|/opt/GUI.for.SingBox/GUI.for.SingBox|$TMP_DIR/install/GUI.for.SingBox|g" \
  "$ROOT_DIR/scripts/rebuild-restart-headless.sh" > "$SCRIPT_PATH"
chmod +x "$SCRIPT_PATH"
export UNIT_TARGET="$TMP_DIR/install/GUI.for.SingBox"
export STARTED="$TMP_DIR/started"
printf 'old' > "$UNIT_TARGET"
unset WEBUI_HEALTH_URL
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
  while [[ $# -gt 1 ]]; do
    if [[ "$1" == "-o" ]]; then
      printf '%s' "${BUILD_VERSION:-new}" > "$2"
      exit "${BUILD_RESULT:-0}"
    fi
    shift
  done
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
case "$1" in
  show) printf '{ path=%s ; argv[]=... ; }\n' "$UNIT_TARGET" ;;
  restart)
    if [[ "$(cat "$UNIT_TARGET")" == reject ]]; then exit 1; fi
    cat "$UNIT_TARGET" > "$STARTED"
    ;;
  is-active)
    if [[ "$(cat "$UNIT_TARGET")" == inactive ]]; then exit 3; fi
    ;;
esac
exit 0
EOF

chmod +x "$FAKE_BIN/pnpm" "$FAKE_BIN/go" "$FAKE_BIN/sudo" "$FAKE_BIN/systemctl"

OUTPUT=$(PATH="$FAKE_BIN:$PATH" "$SCRIPT_PATH" --no-install 2>&1)

if [[ "$OUTPUT" != *"go build ok: build -trimpath -ldflags=-s -w -X guiforcores/bridge.AppVersion="* ]]; then
  printf 'expected a plain Go headless build, got:\n%s\n' "$OUTPUT" >&2
  exit 1
fi

printf 'PASS: rebuild-restart-headless uses the plain Go build\n'
[[ "$(cat "$STARTED")" == new && "$(cat "$UNIT_TARGET.previous")" == old ]]
if PATH="$FAKE_BIN:$PATH" "$SCRIPT_PATH" --no-install --install-path "$TMP_DIR/other" 2>/dev/null; then
  printf 'unexpected update with a mismatched service path\n' >&2
  exit 1
fi
printf 'PASS: installed service starts the rebuilt executable and retains its predecessor\n'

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
if BUILD_VERSION=broken HEALTH_RESPONSE=bad "$SCRIPT_PATH" --no-install >"$TMP_DIR/output" 2>"$TMP_DIR/error"; then
  printf 'broken upgrade succeeded\n' >&2
  exit 1
fi
[[ "$(cat "$UNIT_TARGET")" == new && "$(cat "$STARTED")" == new ]]
printf 'PASS: failed health check restores and restarts the previous installation\n'

unset WEBUI_HEALTH_URL
export UNIT_TARGET="$TMP_DIR/project/build/bin/GUI.for.SingBox"
printf 'local-old' > "$UNIT_TARGET"
BUILD_VERSION=local-next "$SCRIPT_PATH" --no-install
[[ "$(cat "$UNIT_TARGET")" == local-next && "$(cat "$UNIT_TARGET.previous")" == local-old ]]
if BUILD_VERSION=incomplete BUILD_RESULT=1 "$SCRIPT_PATH" --no-install; then
  printf 'unexpected successful build\n' >&2
  exit 1
fi
[[ "$(cat "$UNIT_TARGET")" == local-next && "$(cat "$UNIT_TARGET.previous")" == local-old ]]
for version in reject inactive; do
  if BUILD_VERSION="$version" "$SCRIPT_PATH" --no-install >"$TMP_DIR/output" 2>"$TMP_DIR/error"; then
    printf 'unexpected successful restart of %s\n' "$version" >&2
    exit 1
  fi
  [[ "$(cat "$UNIT_TARGET")" == local-next && "$(cat "$STARTED")" == local-next ]]
done
if compgen -G "$UNIT_TARGET.update.*" >/dev/null; then
  printf 'local staging directory leaked\n' >&2
  exit 1
fi
printf 'PASS: in-tree service retains its executable on build, restart and activation failures\n'
