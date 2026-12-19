#!/usr/bin/env bash
# Terraform запускает этот скрипт с IMAGE и YC_TOKEN в окружении.
set +x
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
: "${IMAGE:?}" "${YC_TOKEN:?}"
[[ "$IMAGE" =~ ^cr\.yandex/[a-z0-9]+/[a-z0-9-]+:[0-9a-f]{24}$ ]] || exit 2
token=$YC_TOKEN
unset YC_TOKEN
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/build/packages" "$work/config"
if [[ -n "${NOTES_APK_DIR:-}" ]]; then
  for repo in main community; do
    mkdir -p "$work/build/packages/$repo/x86_64"
    cp "$NOTES_APK_DIR/$repo/x86_64/"{APKINDEX.tar.gz,*.apk} "$work/build/packages/$repo/x86_64/"
  done
fi
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -trimpath -buildvcs=false \
  -ldflags="-s -w" -o "$work/build/server" ./cmd/server
docker buildx build --platform linux/amd64 --provenance=false --load \
  -f Dockerfile -t "$IMAGE" "$work/build"

# Временный credential helper читает токен из окружения только при push.
# Для сборки и публикации используем один и тот же локальный Docker.
host=$(docker context inspect "$(docker context show)" --format '{{.Endpoints.docker.Host}}')
printf '%s\n' '{"credHelpers":{"cr.yandex":"notes"}}' > "$work/config/config.json"
cat > "$work/docker-credential-notes" <<'HELPER'
#!/bin/sh
[ "$1" = get ] || exit 1
printf '{"Username":"iam","Secret":"%s"}\n' "$YC_TOKEN"
HELPER
chmod 700 "$work/docker-credential-notes"
PATH="$work:$PATH" YC_TOKEN="$token" docker --config "$work/config" --host "$host" push "$IMAGE"
