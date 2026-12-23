#!/bin/sh
set -eu

destination="${1:?Usage: sh scripts/install-yolo-world.sh DIRECTORY}"
script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
mkdir -p "$destination"
temporary="$(mktemp "$destination/.download.XXXXXX")"
trap 'rm -f "$temporary"' EXIT HUP INT TERM

install_file() {
  name="$1"
  url="$2"
  checksum="$3"
  if [ -e "$destination/$name" ]; then
    printf '%s  %s\n' "$checksum" "$destination/$name" | sha256sum -c -
    chmod a+r "$destination/$name"
    return
  fi
  curl --fail --location --show-error --output "$temporary" "$url"
  printf '%s  %s\n' "$checksum" "$temporary" | sha256sum -c -
  chmod a+r "$temporary"
  mv "$temporary" "$destination/$name"
}

world="https://huggingface.co/Instemic/yolo-world-onnx/resolve/7e1d02c9467c32b141df81890737490764776785"
clip="https://huggingface.co/Xenova/clip-vit-base-patch32/resolve/6ef1ebc8b0766a7a8d11b146462c99cdf74dd22d"
install_file yoloworld.onnx "$world/yolov8l-worldv2.onnx" 4650301de54c8a17a4924edb2e68b9f6209a803e02e26b786e5e3a37a5193e35
install_file clip-text.onnx "$clip/onnx/text_model.onnx" 3f6571f5bad13a97c469c1622e1cfc4d9aef78b79fdbfcff804ca357bfada8cc
install_file vocab.json "$clip/vocab.json" 5047b556ce86ccaf6aa22b3ffccfc52d391ea4accdab9c2f2407da5b742d4363
install_file merges.txt "$clip/merges.txt" 9fd691f7c8039210e0fced15865466c65820d09b63988b0174bfe25de299051a
if [ ! -e "$destination/categories.txt" ]; then
  cp "$script_dir/yolo-world-categories.txt" "$destination/categories.txt"
fi
printf '%s\n' 'YOLO-World installed. The YOLO-World weights are licensed AGPL-3.0.'
