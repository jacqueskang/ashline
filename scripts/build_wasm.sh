#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="${1:-$ROOT/site/models}"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

GOROOT="$(go env GOROOT)"
if [ -f "$GOROOT/lib/wasm/wasm_exec.js" ]; then
  cp "$GOROOT/lib/wasm/wasm_exec.js" "$OUT_DIR/wasm_exec.js"
else
  cp "$GOROOT/misc/wasm/wasm_exec.js" "$OUT_DIR/wasm_exec.js"
fi

cp "$ROOT/site/intel/v1/models.json" "$ROOT/cli/internal/intel/snapshot.v1.json"

(cd "$ROOT/cli" && GOOS=js GOARCH=wasm go build -ldflags="-s -w" -o "$OUT_DIR/ashline.wasm" ./cmd/ashline-wasm)
ls -lh "$OUT_DIR/ashline.wasm" "$OUT_DIR/wasm_exec.js"