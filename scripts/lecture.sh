#!/usr/bin/env bash
set +x
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
unset YC_TOKEN
mkdir -p bin
go build -o bin/lecture ./cmd/lecture
worker=$(terraform -chdir=terraform output -raw worker_id)
FOLDER_ID=$(terraform -chdir=terraform output -raw folder_id)
BUCKET=$(terraform -chdir=terraform output -raw bucket_name)
YC_TOKEN=$(yc iam create-token --endpoint api.cloud.yandex.net:443 --impersonate-service-account-id "$worker")
test -n "$YC_TOKEN"
export FOLDER_ID BUCKET YC_TOKEN
exec bin/lecture "$@"
