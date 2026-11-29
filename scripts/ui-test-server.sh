#!/bin/sh
# Starts the app against a fresh copy of test-data/fast-fotos-test.db and the
# photos in test-photos, for the front-end tests in playwright/ui.
set -eu

cd "$(dirname "$0")/.."
data_dir="test-results/ui-data"
rm -rf "$data_dir"
mkdir -p "$data_dir" bin
cp test-data/fast-fotos-test.db "$data_dir/fast-fotos.db"

CGO_ENABLED=1 go build -o bin/fast-fotos-ui ./cmd/fast-fotos
LISTEN_ADDR="127.0.0.1:${UI_TEST_PORT:-18091}" \
PHOTO_ROOT="$PWD/test-photos" \
DATABASE_PATH="$PWD/$data_dir/fast-fotos.db" \
GEONAMES_DIR="" OBJECT_MODEL_DIR="" \
exec bin/fast-fotos-ui
