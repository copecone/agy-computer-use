#!/usr/bin/env sh
set -eu

PLUGIN_NAME="agy-computer-use"
PLUGIN_DIR="${AGY_PLUGIN_DIR:-$HOME/.gemini/config/plugins/$PLUGIN_NAME}"
HOST="${AGY_CU_HOST:-https://github.com}"
REPO="${AGY_CU_REPO:-copecone/agy-computer-use}"
VERSION="${AGY_CU_VERSION:-latest}"
FORCE_RELEASE=0

log() { printf '[agy-computer-use] %s\n' "$*"; }
die() { printf '[agy-computer-use] error: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<EOF
Usage: install.sh [options]

Installs agy-computer-use as a self-contained Antigravity plugin with
AGY_ALLOW_SELF_CONTROL=0 (safe default).

Modes:
  Local repo:  Run inside a cloned repo to build from source and install.
  Release:     Pass --repo <owner/repo> (or pipe from curl) to download
               prebuilt binaries from GitHub Releases with SHA-256 check.

Options:
  --host <url>          Git forge base URL (default: https://github.com)
  --repo <owner/repo>   Repository for release downloads (default: copecone/agy-computer-use)
  --version <tag>       Release tag (default: latest)
  --release             Force downloading prebuilt release even inside a local repo
  --dir <path>          Plugin install directory (default: ~/.gemini/config/plugins/agy-computer-use)
  --uninstall           Remove the installed plugin directory
  -h, --help            Show this help
EOF
}

UNINSTALL=0
while [ $# -gt 0 ]; do
  case "$1" in
    --host)    HOST="${2:-}"; shift 2 ;;
    --repo)    REPO="${2:-}"; FORCE_RELEASE=1; shift 2 ;;
    --version) VERSION="${2:-}"; FORCE_RELEASE=1; shift 2 ;;
    --release) FORCE_RELEASE=1; shift ;;
    --dir)     PLUGIN_DIR="${2:-}"; shift 2 ;;
    --uninstall) UNINSTALL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1 (try --help)" ;;
  esac
done

if [ "$UNINSTALL" = "1" ]; then
  if command -v agy >/dev/null 2>&1; then
    agy plugin disable "$PLUGIN_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$PLUGIN_DIR"
  log "Removed $PLUGIN_DIR"
  exit 0
fi

detect_platform() {
  OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
  ARCH="$(uname -m)"
  case "$OS" in
    linux)  OS="linux" ;;
    darwin) OS="darwin" ;;
    *)      die "unsupported OS: $OS" ;;
  esac
  case "$ARCH" in
    x86_64|amd64)  ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
    *)             die "unsupported arch: $ARCH" ;;
  esac
}

find_go() {
  if [ -n "${GO:-}" ] && [ -x "$GO" ]; then
    printf '%s' "$GO"
    return
  fi
  if command -v go >/dev/null 2>&1; then
    command -v go
    return
  fi
  for p in /usr/local/go/bin/go "$HOME"/sdk/go*/bin/go; do
    if [ -x "$p" ]; then
      printf '%s' "$p"
      return
    fi
  done
  die "go not found in PATH (install Go 1.24+ or set GO=/path/to/go)"
}

find_cargo() {
  if [ -n "${CARGO:-}" ] && [ -x "$CARGO" ]; then
    printf '%s' "$CARGO"
    return
  fi
  if command -v cargo >/dev/null 2>&1; then
    command -v cargo
    return
  fi
  if [ -x "$HOME/.cargo/bin/cargo" ]; then
    printf '%s' "$HOME/.cargo/bin/cargo"
    return
  fi
  die "cargo not found in PATH (install Rust via rustup or set CARGO=/path/to/cargo)"
}

write_mcp_config() {
  bin_dir="$1"
  cat > "$PLUGIN_DIR/mcp_config.json" <<EOF
{
  "mcpServers": {
    "agy-computer-use": {
      "command": "$bin_dir/agy-cu-server",
      "args": [],
      "env": {
        "AGY_CU_NATIVE_BIN": "$bin_dir/agy-cu-native",
        "AGY_ALLOW_SELF_CONTROL": "0"
      }
    }
  }
}
EOF
}

install_from_local_repo() {
  repo_root="$1"
  go_bin="$(find_go)"
  cargo_bin="$(find_cargo)"

  log "Building agy-cu-server (Go) and agy-cu-native (Rust) from $repo_root..."
  mkdir -p "$PLUGIN_DIR/bin" "$PLUGIN_DIR/skills/computer-use"

  (cd "$repo_root/server" && "$go_bin" build -o "$PLUGIN_DIR/bin/.agy-cu-server.tmp" ./cmd/agy-cu-server)
  install -m 755 "$PLUGIN_DIR/bin/.agy-cu-server.tmp" "$PLUGIN_DIR/bin/agy-cu-server"
  rm -f "$PLUGIN_DIR/bin/.agy-cu-server.tmp"

  (cd "$repo_root/native" && "$cargo_bin" build --release)
  install -m 755 "$repo_root/native/target/release/agy-cu-native" "$PLUGIN_DIR/bin/agy-cu-native"

  cp "$repo_root/plugin/plugin.json" "$PLUGIN_DIR/plugin.json"
  cp "$repo_root/plugin/skills/computer-use/SKILL.md" "$PLUGIN_DIR/skills/computer-use/SKILL.md"
  write_mcp_config "$PLUGIN_DIR/bin"
}

verify_sha256() {
  file="$1"
  sums="$2"
  expected="$(awk -v f="$(basename "$file")" '$2 == f { print $1 }' "$sums")"
  [ -n "$expected" ] || die "checksum entry missing for $(basename "$file")"
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    actual="$(shasum -a 256 "$file" | awk '{print $1}')"
  else
    die "neither sha256sum nor shasum found for archive verification"
  fi
  [ "$actual" = "$expected" ] || die "SHA-256 mismatch (expected $expected, got $actual)"
}

install_from_release() {
  [ -n "$REPO" ] || die "run inside the repo directory or pass --repo <owner/repo>"
  command -v curl >/dev/null 2>&1 || die "curl is required for release downloads"
  command -v tar >/dev/null 2>&1 || die "tar is required for release downloads"
  detect_platform

  if [ "$VERSION" = "latest" ]; then
    base_url="${HOST%/}/$REPO/releases/download/latest"
    # GitHub/Forgejo also serve /releases/latest/download; fall back cleanly.
    alt_url="${HOST%/}/$REPO/releases/latest/download"
  else
    base_url="${HOST%/}/$REPO/releases/download/$VERSION"
    alt_url="$base_url"
  fi

  archive="${PLUGIN_NAME}-${OS}-${ARCH}.tar.gz"
  tmp_dir="$(mktemp -d)"
  trap 'rm -rf "$tmp_dir"' EXIT

  log "Downloading $archive from $HOST/$REPO ($VERSION)..."
  if ! curl -fsSL "$alt_url/$archive" -o "$tmp_dir/$archive"; then
    curl -fsSL "$base_url/$archive" -o "$tmp_dir/$archive"
    curl -fsSL "$base_url/checksums.txt" -o "$tmp_dir/checksums.txt"
  else
    curl -fsSL "$alt_url/checksums.txt" -o "$tmp_dir/checksums.txt"
  fi
  verify_sha256 "$tmp_dir/$archive" "$tmp_dir/checksums.txt"

  mkdir -p "$PLUGIN_DIR/bin" "$PLUGIN_DIR/skills/computer-use"
  tar -xzf "$tmp_dir/$archive" -C "$tmp_dir"

  install -m 755 "$tmp_dir/bin/agy-cu-server" "$PLUGIN_DIR/bin/agy-cu-server"
  install -m 755 "$tmp_dir/bin/agy-cu-native" "$PLUGIN_DIR/bin/agy-cu-native"
  cp "$tmp_dir/plugin/plugin.json" "$PLUGIN_DIR/plugin.json"
  cp "$tmp_dir/plugin/skills/computer-use/SKILL.md" "$PLUGIN_DIR/skills/computer-use/SKILL.md"
  write_mcp_config "$PLUGIN_DIR/bin"
}

post_install() {
  log "Installed to $PLUGIN_DIR (AGY_ALLOW_SELF_CONTROL=0)"

  if command -v agy >/dev/null 2>&1; then
    agy plugin validate "$PLUGIN_DIR" || true
    agy plugin enable "$PLUGIN_NAME" >/dev/null 2>&1 || true
  else
    log "Tip: enable '$PLUGIN_NAME' in Antigravity Customizations -> Plugins."
  fi

  if [ "$(uname -s)" = "Linux" ]; then
    if ! id -nG 2>/dev/null | grep -qw input; then
      log "Optional: for physical-mouse auto-pause on Wayland, run: sudo usermod -aG input \"\$USER\" (then re-login)"
    fi
  fi
}

SCRIPT_DIR=""
if [ -n "${0:-}" ] && [ -f "$0" ]; then
  SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
fi

if [ "$FORCE_RELEASE" = "0" ] && [ -n "$SCRIPT_DIR" ] && [ -f "$SCRIPT_DIR/server/go.mod" ] && [ -f "$SCRIPT_DIR/native/Cargo.toml" ]; then
  install_from_local_repo "$SCRIPT_DIR"
elif [ "$FORCE_RELEASE" = "0" ] && [ -f "./server/go.mod" ] && [ -f "./native/Cargo.toml" ]; then
  install_from_local_repo "$(pwd)"
else
  install_from_release
fi

post_install
