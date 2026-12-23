#!/bin/sh
set -eu

destination="${1:?Usage: scripts/install-face-models.sh MODEL_DIRECTORY}"
mkdir -p "$destination"
temporary="$(mktemp "$destination/.face-download.XXXXXX")"
trap 'rm -f "$temporary"' EXIT HUP INT TERM

install_model() {
  name="$1" url="$2" checksum="$3"
  if [ -e "$destination/$name" ]; then
    printf '%s  %s\n' "$checksum" "$destination/$name" | sha256sum -c -
  else
    curl --fail --location --show-error --output "$temporary" "$url"
    printf '%s  %s\n' "$checksum" "$temporary" | sha256sum -c -
    chmod 644 "$temporary"
    mv "$temporary" "$destination/$name"
  fi
  chmod 644 "$destination/$name"
}

base=https://media.githubusercontent.com/media/opencv/opencv_zoo
install_model face_detection_yunet_2026may.onnx "$base/26cc381e4d2594bb9f47a26eb8fd96c94a13660d/models/face_detection_yunet/face_detection_yunet_2026may.onnx" ebafce4e3c118d6554634be5c27ab333b4c047a9a8c3faf1d7cf93101c22f0f0
install_model face_recognition_sface_2021dec.onnx "$base/ba91a3b91d00d76e86540d4013f944bd6b514e39/models/face_recognition_sface/face_recognition_sface_2021dec.onnx" 0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79
printf '%s\n' 'YuNet: MIT (https://github.com/opencv/opencv_zoo/blob/26cc381e4d2594bb9f47a26eb8fd96c94a13660d/models/face_detection_yunet/LICENSE)'
printf '%s\n' 'SFace: Apache-2.0 (https://github.com/opencv/opencv_zoo/blob/ba91a3b91d00d76e86540d4013f944bd6b514e39/models/face_recognition_sface/LICENSE)'
printf '%s\n' 'Models installed. ONNX Runtime is reused from OBJECT_MODEL_DIR; it is not installed here.'
