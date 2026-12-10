#!/bin/sh
# Миграции Ledger (таблицы budgets, expenses) и Auth (таблица users).
# У Auth своя таблица версий goose, чтобы номера миграций сервисов не пересекались.
set -eu
: "${DATABASE_URL:?DATABASE_URL не задана}"

echo "migrate: Ledger"
goose -dir /migrations/ledger postgres "$DATABASE_URL" up
echo "migrate: Auth"
goose -dir /migrations/auth -table auth_goose_db_version postgres "$DATABASE_URL" up
echo "migrate: готово"
