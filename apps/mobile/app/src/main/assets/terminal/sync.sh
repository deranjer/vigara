#!/bin/sh
# Run after pnpm install at the repository root. Android builds work without Node.
set -eu
cd "$(dirname "$0")"
packages="$(git rev-parse --show-toplevel)/apps/web/node_modules/@xterm"
cp "$packages/xterm/lib/xterm.js" "$packages/xterm/css/xterm.css" "$packages/addon-fit/lib/addon-fit.js" .
cp "$packages/xterm/LICENSE" LICENSE-xterm
cp "$packages/addon-fit/LICENSE" LICENSE-fit
