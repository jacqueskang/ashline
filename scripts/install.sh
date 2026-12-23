#!/bin/sh
set -eu

REPO="jacqueskang/ashline"
INSTALL_DIR="${ASHLINE_INSTALL_DIR:-$HOME/.local/bin}"

err() {
  printf 'ashline-install: error: %s\n' "$1" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

detect_os() {
  raw_os="$(uname -s 2>/dev/null | tr '[:upper:]' '[:lower:]')"
  case "$raw_os" in
    linux) echo "linux" ;;
    darwin) echo "darwin" ;;
    *) err "unsupported OS: $raw_os (supported: linux, darwin)" ;;
  esac
}

detect_arch() {
  raw_arch="$(uname -m 2>/dev/null | tr '[:upper:]' '[:lower:]')"
  case "$raw_arch" in
    x86_64 | amd64) echo "amd64" ;;
    aarch64 | arm64) echo "arm64" ;;
    *) err "unsupported architecture: $raw_arch (supported: amd64, arm64)" ;;
  esac
}

download() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 -o "$out" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$out" "$url"
  else
    err "either curl or wget is required"
  fi
}

fetch_latest_tag() {
  api_url="https://api.github.com/repos/${REPO}/releases/latest"
  if command -v curl >/dev/null 2>&1; then
    body="$(curl -fsSL --retry 3 "$api_url")" || err "failed to query latest release from GitHub API"
  elif command -v wget >/dev/null 2>&1; then
    body="$(wget -qO- "$api_url")" || err "failed to query latest release from GitHub API"
  else
    err "either curl or wget is required"
  fi
  tag="$(printf '%s\n' "$body" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  [ -n "$tag" ] || err "could not determine latest release tag from GitHub API"
  printf '%s' "$tag"
}

compute_sha256() {
  file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    err "either sha256sum or shasum is required for checksum verification"
  fi
}

main() {
  need_cmd tar
  need_cmd awk
  need_cmd sed
  need_cmd mktemp

  os="$(detect_os)"
  arch="$(detect_arch)"

  if [ -n "${ASHLINE_VERSION:-}" ]; then
    raw_ver="$ASHLINE_VERSION"
  else
    raw_ver="$(fetch_latest_tag)"
  fi

  case "$raw_ver" in
    v*) tag="$raw_ver"; ver="${raw_ver#v}" ;;
    *) tag="v${raw_ver}"; ver="$raw_ver" ;;
  esac

  case "$ver" in
    '' | *[!0-9A-Za-z._-+]*) err "invalid version: $raw_ver" ;;
  esac

  archive="ashline_${ver}_${os}_${arch}.tar.gz"
  base_url="https://github.com/${REPO}/releases/download/${tag}"

  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' EXIT INT TERM HUP

  printf 'Downloading %s (%s)...\n' "$archive" "$tag"
  download "${base_url}/${archive}" "${tmpdir}/${archive}"
  download "${base_url}/checksums.txt" "${tmpdir}/checksums.txt"

  expected="$(awk -v f="$archive" '$2 == f || $2 == "*"f {print $1; exit}' "${tmpdir}/checksums.txt")"
  [ -n "$expected" ] || err "checksum entry not found for ${archive} in checksums.txt"

  actual="$(compute_sha256 "${tmpdir}/${archive}")"
  if [ "$expected" != "$actual" ]; then
    err "SHA-256 mismatch for ${archive} (expected ${expected}, got ${actual})"
  fi

  tar -xzf "${tmpdir}/${archive}" -C "$tmpdir"
  [ -f "${tmpdir}/ashline" ] || err "archive did not contain expected binary 'ashline'"

  mkdir -p "$INSTALL_DIR"
  install_path="${INSTALL_DIR}/ashline"
  cp "${tmpdir}/ashline" "$install_path"
  chmod 755 "$install_path"

  installed_ver="$("$install_path" version 2>/dev/null || printf 'ashline %s' "$ver")"
  printf 'Installed %s to %s\n' "$installed_ver" "$install_path"

  case ":${PATH:-}:" in
    *":${INSTALL_DIR}:"*) ;;
    *)
      printf '\n%s is not in your PATH. Add it with:\n' "$INSTALL_DIR"
      printf '  export PATH="%s:$PATH"\n' "$INSTALL_DIR"
      ;;
  esac
}

main "$@"
