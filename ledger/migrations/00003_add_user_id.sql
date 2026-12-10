-- +goose Up
-- Данные принадлежат пользователю (id из сервиса Auth, приходит в JWT).
-- Существующие строки достаются пользователю 0 — «без владельца».
ALTER TABLE budgets  ADD COLUMN user_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE expenses ADD COLUMN user_id BIGINT NOT NULL DEFAULT 0;

-- Бюджет уникален в пределах пользователя: upsert по (user_id, category).
ALTER TABLE budgets DROP CONSTRAINT budgets_category_key;
ALTER TABLE budgets ADD CONSTRAINT budgets_user_category_key UNIQUE (user_id, category);

-- Все запросы к расходам фильтруются по пользователю, затем по категории и дате.
DROP INDEX expenses_category_date_idx;
CREATE INDEX expenses_user_category_date_idx ON expenses (user_id, category, date);

-- +goose Down
DROP INDEX expenses_user_category_date_idx;
CREATE INDEX expenses_category_date_idx ON expenses (category, date);
ALTER TABLE budgets DROP CONSTRAINT budgets_user_category_key;
ALTER TABLE budgets ADD CONSTRAINT budgets_category_key UNIQUE (category);
ALTER TABLE expenses DROP COLUMN user_id;
ALTER TABLE budgets  DROP COLUMN user_id;
