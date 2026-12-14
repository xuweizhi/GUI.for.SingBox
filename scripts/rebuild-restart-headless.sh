#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SERVICE_NAME="gui.for.singbox-headless"
check_health() {
  [[ -n "${WEBUI_HEALTH_URL:-}" ]] || return 0
  local response
  for _ in {1..15}; do
    if response=$(curl --noproxy '*' --fail --silent --max-time 2 -- "$WEBUI_HEALTH_URL") && [[ "$response" == '{"status":"ok"}' ]]; then
      return 0
    fi
    sleep 1
  done
  printf 'WebUI health check timed out\n' >&2
  return 1
}
SKIP_INSTALL=0
STATUS_ONLY=0
RESTART_ONLY=0
INSTALL_PATH=""

usage() {
  cat <<'EOF'
Usage: ./scripts/rebuild-restart-headless.sh [--no-install] [--service <name>] [--install-path <path>] [--status-only] [--restart-only]

Options:
  --no-install       Skip pnpm install --frozen-lockfile
  --service <name>   Override the systemd service name
  --install-path     Absolute path to the executable in a custom unit
  --status-only      Show systemd status only
  --restart-only     Restart and show status without rebuilding
  -h, --help         Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-install)
      SKIP_INSTALL=1
      shift
      ;;
    --service)
      if [[ $# -lt 2 ]]; then
        printf 'Missing value for --service\n' >&2
        usage >&2
        exit 1
      fi
      SERVICE_NAME="$2"
      shift 2
      ;;
    --install-path)
      if [[ $# -lt 2 || "${2:-}" != /* ]]; then
        printf 'Expected an absolute executable path after --install-path\n' >&2
        exit 1
      fi
      INSTALL_PATH="$2"
      shift 2
      ;;
    --status-only)
      STATUS_ONLY=1
      shift
      ;;
    --restart-only)
      RESTART_ONLY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'Unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ "$STATUS_ONLY" -eq 1 ]]; then
  systemctl status "$SERVICE_NAME" --no-pager
  exit 0
fi

if [[ "$RESTART_ONLY" -eq 1 ]]; then
  sudo systemctl restart "$SERVICE_NAME"
  check_health
  systemctl status "$SERVICE_NAME" --no-pager
  exit 0
fi

BUILT="$ROOT_DIR/build/bin/GUI.for.SingBox"
sudo systemctl daemon-reload
unit=$(systemctl show --property=ExecStart --value "$SERVICE_NAME")
if [[ ! "$unit" =~ path=([^\;[:space:]]+) ]]; then
  printf 'Could not determine the executable for %s. Check ExecStart.\n' "$SERVICE_NAME" >&2
  exit 1
fi
target="${BASH_REMATCH[1]}"
if [[ -z "$INSTALL_PATH" ]]; then
  if [[ "$target" == "$BUILT" ]]; then
    INSTALL_PATH="$BUILT"
  else
    INSTALL_PATH="/opt/GUI.for.SingBox/GUI.for.SingBox"
  fi
fi
if [[ "$target" != "$INSTALL_PATH" ]]; then
  printf 'ExecStart uses %s, expected %s. Verify the unit and specify --install-path.\n' "$target" "$INSTALL_PATH" >&2
  exit 1
fi
if [[ -L "$target" || ( ! -f "$target" && ( "$target" != "$BUILT" || -e "$target" ) ) ]]; then
  printf 'Expected an existing regular executable at %s\n' "$target" >&2
  exit 1
fi

cd "$ROOT_DIR/frontend"
APP_VERSION="$(git -C "$ROOT_DIR" describe --tags --always --dirty 2>/dev/null || printf 'dev')"
if [[ "$SKIP_INSTALL" -eq 0 ]]; then
  pnpm install --frozen-lockfile
fi
if [[ -x ./node_modules/.bin/vue-tsc && -x ./node_modules/.bin/vite ]]; then
  ./node_modules/.bin/vue-tsc --build
  VITE_APP_VERSION="$APP_VERSION" ./node_modules/.bin/vite build
else
  VITE_APP_VERSION="$APP_VERSION" pnpm build
fi

cd "$ROOT_DIR"
mkdir -p build/bin
stage=''
cleanup_stage() {
  if [[ -z "$stage" ]]; then return; fi
  if [[ "$target" == "$BUILT" ]]; then
    rm -f -- "$stage/next" "$stage/previous"
    rmdir -- "$stage"
  else
    sudo rm -f -- "$stage/next" "$stage/previous"
    sudo rmdir -- "$stage"
  fi
}
trap cleanup_stage EXIT

# A checkout can be the installation. Build beside the live binary in that
# case, keeping the service and its previous version intact on compile errors.
output="$BUILT"
if [[ "$target" == "$BUILT" ]]; then
  stage=$(mktemp -d -- "$target.update.XXXXXXXX")
  output="$stage/next"
fi
go build -trimpath -ldflags="-s -w -X guiforcores/bridge.AppVersion=$APP_VERSION" -o "$output" .

can_restore=0
if [[ "$target" == "$BUILT" ]]; then
  if [[ -f "$target" ]]; then
    cp -p -- "$target" "$stage/previous"
    mv -fT -- "$stage/previous" "$target.previous"
    can_restore=1
  fi
  mv -fT -- "$stage/next" "$target"
else
  # Stage beside the executable so rename is atomic even across filesystems.
  stage=$(sudo mktemp -d -- "$target.update.XXXXXXXX")
  sudo install -m 0755 -- "$BUILT" "$stage/next"
  sudo cmp -s -- "$BUILT" "$stage/next"
  sudo cp -p -- "$target" "$stage/previous"
  sudo mv -fT -- "$stage/previous" "$target.previous"
  can_restore=1
  sudo mv -fT -- "$stage/next" "$target"
fi

if ! sudo systemctl restart "$SERVICE_NAME" || ! check_health || ! systemctl is-active --quiet "$SERVICE_NAME"; then
  if [[ "$can_restore" -eq 1 ]]; then
    printf 'Update failed. Restoring the previous executable.\n' >&2
    if [[ "$target" == "$BUILT" ]]; then
      mv -fT -- "$target.previous" "$target"
    else
      sudo mv -fT -- "$target.previous" "$target"
    fi
    sudo systemctl restart "$SERVICE_NAME"
    systemctl is-active --quiet "$SERVICE_NAME"
  fi
  exit 1
fi
systemctl status "$SERVICE_NAME" --no-pager
