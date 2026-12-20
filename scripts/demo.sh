#!/usr/bin/env bash
# Сценарий проверки CashCraft по cURL: все основные эндпоинты по очереди.
#
#   ./scripts/demo.sh                          # против http://localhost:8080
#   ./scripts/demo.sh https://api.example.com  # против другого адреса
#
# Нужны curl и запущенный стенд (make compose-up). Повторные запуски безопасны:
# пользователь регистрируется один раз, категория для проверки бюджета — новая каждый раз.
set -euo pipefail

API="${1:-http://localhost:8080}"
LOGIN="${DEMO_LOGIN:-demo}"
PASSWORD="${DEMO_PASSWORD:-demo-password}"
RUN="$(date +%s)"

step() { printf '\n\033[1;34m== %s\033[0m\n' "$*"; }
show() { printf '\033[2m$ %s\033[0m\n' "$*"; }

# req METHOD PATH [BODY] — печатает статус и тело ответа.
req() {
  local method="$1" path="$2" body="${3:-}"
  show "curl -X $method $API$path${body:+ -d '$body'}"
  if [[ -n "$body" ]]; then
    # Тело — через stdin: в Git Bash на Windows кириллица в аргументах curl искажается.
    printf '%s' "$body" | curl -sS -X "$method" "$API$path" -H "Authorization: Bearer ${TOKEN:-}" \
      -H 'Content-Type: application/json' --data-binary @- -w '\n-> HTTP %{http_code}\n'
  else
    curl -sS -X "$method" "$API$path" -H "Authorization: Bearer ${TOKEN:-}" -w '\n-> HTTP %{http_code}\n'
  fi
}

step "1. Сервис жив: GET /ping, GET /ready"
req GET /ping
req GET /ready

step "2. Без токена прикладные маршруты закрыты → 401"
TOKEN="" req GET /api/transactions

step "3. Регистрация (повторный запуск → 409, логин уже занят)"
req POST /api/auth/register "{\"login\":\"$LOGIN\",\"password\":\"$PASSWORD\"}"

step "4. Вход: получаем JWT"
show "curl -X POST $API/api/auth/login -d '{\"login\":\"$LOGIN\",\"password\":\"***\"}'"
LOGIN_RESP="$(curl -sS -X POST "$API/api/auth/login" -H 'Content-Type: application/json' \
  -d "{\"login\":\"$LOGIN\",\"password\":\"$PASSWORD\"}")"
TOKEN="$(printf '%s' "$LOGIN_RESP" | grep -o '"access_token":"[^"]*"' | cut -d'"' -f4)"
if [[ -z "$TOKEN" ]]; then
  echo "не удалось получить токен: $LOGIN_RESP" >&2
  exit 1
fi
echo "токен: ${TOKEN:0:40}…"

step "5. Бюджеты: upsert по категории (201) и список (кеш Redis budgets:all)"
CAT="кино-$RUN"
req POST /api/budgets '{"category":"еда","limit":20000}'
req POST /api/budgets "{\"category\":\"$CAT\",\"limit\":1000}"
req GET /api/budgets

step "6. Транзакции: 201, ошибка валидации 400, превышение бюджета 409 (запись не создаётся)"
TODAY="$(date +%Y-%m-%d)"
req POST /api/transactions "{\"amount\":450,\"category\":\"еда\",\"description\":\"ланч\",\"date\":\"$TODAY\"}"
req POST /api/transactions "{\"amount\":800,\"category\":\"$CAT\",\"description\":\"билеты\",\"date\":\"$TODAY\"}"
req POST /api/transactions "{\"amount\":-5,\"category\":\"еда\"}"
req POST /api/transactions "{\"amount\":300,\"category\":\"$CAT\",\"description\":\"попкорн\",\"date\":\"$TODAY\"}"

step "7. Отчёт за текущий месяц: первый запрос X-Cache: MISS, повторный — HIT"
FROM="$(date +%Y-%m)-01"
for i in 1 2; do
  show "curl -i $API/api/reports/summary?from=$FROM&to=$TODAY"
  curl -sS -D - -o /tmp/cashcraft-report.json "$API/api/reports/summary?from=$FROM&to=$TODAY" \
    -H "Authorization: Bearer $TOKEN" | grep -i '^x-cache'
done
cat /tmp/cashcraft-report.json

step "8. Экспорт CSV: транзакции и отчёт"
show "curl $API/api/transactions/export.csv?from=$FROM&to=$TODAY"
curl -sS "$API/api/transactions/export.csv?from=$FROM&to=$TODAY" -H "Authorization: Bearer $TOKEN" | head -5
show "curl $API/api/reports/summary/export.csv?from=$FROM&to=$TODAY"
curl -sS "$API/api/reports/summary/export.csv?from=$FROM&to=$TODAY" -H "Authorization: Bearer $TOKEN"

step "9. Импорт CSV (выгрузка банка: ; и русские колонки) — сводка с ошибками по строкам"
CSV="Дата;Сумма;Категория;Описание
$(date +%d.%m.%Y);-1 250,50;Транспорт;Такси
$(date +%d.%m.%Y);abc;Еда;сломанная сумма
$(date +%d.%m.%Y);-5000;$CAT;не влезает в бюджет"
show "curl -X POST $API/api/transactions/import -H 'Content-Type: text/csv' --data-binary @bank.csv"
printf '%s\n' "$CSV" | curl -sS -X POST "$API/api/transactions/import" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: text/csv' --data-binary @- -w '\n-> HTTP %{http_code}\n'

step "10. После импорта кеш отчётов сброшен: снова MISS"
curl -sS -D - -o /dev/null "$API/api/reports/summary?from=$FROM&to=$TODAY" -H "Authorization: Bearer $TOKEN" | grep -i '^x-cache'

step "11. Данные у каждого пользователя свои: второй пользователь видит пустой список"
OTHER="demo-other"
curl -sS -o /dev/null -X POST "$API/api/auth/register" -H 'Content-Type: application/json' \
  -d "{\"login\":\"$OTHER\",\"password\":\"$PASSWORD\"}" || true
OTHER_TOKEN="$(curl -sS -X POST "$API/api/auth/login" -H 'Content-Type: application/json' \
  -d "{\"login\":\"$OTHER\",\"password\":\"$PASSWORD\"}" | grep -o '"access_token":"[^"]*"' | cut -d'"' -f4)"
TOKEN="$OTHER_TOKEN" req GET /api/budgets

if command -v docker >/dev/null && docker compose ps redis >/dev/null 2>&1; then
  step "12. Ключи в Redis и их TTL (у пользователя N — префикс user:N:)"
  for key in $(docker compose exec -T redis redis-cli --scan --pattern '*report:summary:*') \
             $(docker compose exec -T redis redis-cli --scan --pattern '*budgets:all'); do
    echo "$key  TTL=$(docker compose exec -T redis redis-cli TTL "$key")"
  done
fi

printf '\n\033[1;32mГотово.\033[0m Логи кеша: docker compose logs ledger | grep -E "cache (hit|miss)|кеш"\n'
