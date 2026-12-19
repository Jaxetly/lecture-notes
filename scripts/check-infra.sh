#!/usr/bin/env bash
# Проверяем только маршруты и права, без создания задач и вызовов моделей.
set +x
set -euo pipefail
cd "$(dirname "$0")/.."
site=$(terraform -chdir=terraform output -raw site_url)
bucket=$(terraform -chdir=terraform output -raw bucket_name)
[[ $site = https://*/ && -n $bucket ]] || exit 1

check_http() {
  local title=$1 expected=$2 code
  shift 2
  code=$(curl -q -sS --max-time 60 -o /dev/null -w '%{http_code}' "$@")
  if [[ ! $code =~ ^($expected)$ ]]; then
    echo "$title — ожидался HTTP $expected, получен $code" >&2
    exit 1
  fi
  echo "$title — HTTP $code"
}

check_http 'Главная страница' 200 "$site"
check_http 'Стили Bootstrap' 200 "${site}static/bootstrap.min.css"
check_http 'Стили Montserrat' 200 "${site}static/montserrat.css"
for subset in cyrillic latin; do
  check_http "Шрифт Montserrat ($subset)" 200 "${site}static/montserrat-$subset-wght-normal.woff2"
done
check_http 'Общий список задач' 200 "${site}jobs"
check_http 'Пустая форма' 422 --data 'title=&url=' "${site}jobs"
check_http 'Нет документа у неизвестной задачи' 404 "${site}jobs/00000000-0000-4000-8000-000000000000/pdf"
curl -q -fsS --max-time 60 "${site}healthz" | jq -e '.status == "ok"' >/dev/null
echo 'HTTPS и подключение к таблице задач работают'
check_http 'Вызов обработчика через публичный шлюз' 404 -X POST "${site}tick"
check_http 'Анонимный просмотр списка файлов' 403 \
  "https://storage.yandexcloud.net/$bucket/?list-type=2&max-keys=1"

# Берём адреса из того же состояния, что и адрес шлюза.
containers=$(terraform -chdir=terraform show -json | jq -ce '
  [.values.root_module.resources[]
   | select(.type == "yandex_serverless_container" and .name == "app")
   | {key: .index, value: .values.url}] | from_entries')
for mode in web worker; do
  url=$(jq -er --arg mode "$mode" '.[$mode]' <<<"$containers")
  [[ $url == https://* ]] || exit 1
  check_http "Анонимный запрос напрямую к $mode" '401|403' "${url%/}/"
done
