-- +goose Up
-- Пользователи сервиса Auth. Пароль хранится только как bcrypt-хеш.
-- Миграции Auth применяются с отдельной таблицей версий goose
-- (-table auth_goose_db_version), чтобы не пересекаться с миграциями Ledger.
CREATE TABLE users (
    id            BIGSERIAL PRIMARY KEY,
    login         TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS users;
