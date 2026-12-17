#!/usr/bin/env bash
# Build the Pages artifact from a disposable Northwind server and local sources.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
output=${1:-"$root/site/dist"}
mkdir -p "$output"
output=$(cd "$output" && pwd)
cd "$root"

cp -R site/static/. "$output/"
mkdir -p "$output/assets/app"
cp -R web/static/css web/static/img "$output/assets/app/"
find "$output/assets/app" -type f -name '*.gz' -delete
cp web/static/{app,dashboards,sortable.min,whiteboard}.js web/static/sortable.LICENSE "$output/assets/app/"
node e2e/pages-capture.mjs "$output"
npm --prefix site run storybook:build -- --output-dir "$output/storybook"
