-- +goose Up
-- Версия данных пользователя. Растёт тем же запросом, что меняет бюджеты и траты,
-- и входит в ключи кеша Redis: после записи старые ключи больше не читаются.
CREATE TABLE data_versions (
    user_id BIGINT PRIMARY KEY,
    version BIGINT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS data_versions;
