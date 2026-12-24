#!/bin/sh

set -eu

geonames_directory="${GEONAMES_DIR:-}"
object_model_directory="${OBJECT_MODEL_DIR:-}"
if [ -n "$object_model_directory" ]; then
  YOLO_WORLD_MODEL_DIR="${YOLO_WORLD_MODEL_DIR:-${object_model_directory%/}/yolo-world}"
  FACE_MODEL_DIR="${FACE_MODEL_DIR:-${object_model_directory%/}/faces}"
  export YOLO_WORLD_MODEL_DIR FACE_MODEL_DIR
fi
world_model_directory="${YOLO_WORLD_MODEL_DIR:-}"
face_model_directory="${FACE_MODEL_DIR:-}"

database_path="${DATABASE_PATH:-}"
if [ -n "$database_path" ]; then
  mkdir -p "$(dirname "$database_path")"
  chown appuser:appuser "$(dirname "$database_path")"
fi

if [ -n "$geonames_directory" ]; then
  chown appuser:appuser "$geonames_directory"
fi

if [ "${GEONAMES_AUTO_INSTALL:-true}" = "true" ] && [ -n "$geonames_directory" ]; then
  gosu appuser /usr/local/bin/install-geonames.sh "$geonames_directory"
fi

if [ -n "$object_model_directory" ]; then
  mkdir -p "$object_model_directory"
  chown appuser:appuser "$object_model_directory"
fi
if [ "${OBJECT_AUTO_INSTALL:-true}" = "true" ] && [ -n "$object_model_directory" ]; then
  gosu appuser /usr/local/bin/install-onnx.sh "$object_model_directory"
fi

install_optional_models() {
  directory="$1"
  installer="$2"
  if ! (mkdir -p "$directory" &&
        chown appuser:appuser "$directory" &&
        gosu appuser "$installer" "$directory"); then
    printf 'Warning: could not install optional models in %s; the application will continue without them.\n' "$directory" >&2
  fi
}

if [ "${YOLO_WORLD_AUTO_INSTALL:-true}" = "true" ] && [ -n "$world_model_directory" ]; then
  install_optional_models "$world_model_directory" /usr/local/bin/install-yolo-world.sh
fi
if [ "${FACE_AUTO_INSTALL:-true}" = "true" ] && [ -n "$face_model_directory" ]; then
  install_optional_models "$face_model_directory" /usr/local/bin/install-face-models.sh
fi

exec gosu appuser /usr/local/bin/fast-fotos
