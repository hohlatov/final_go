package domain

import "context"

// Владелец данных.
//
// Транзакции и бюджеты принадлежат пользователю: каждый видит и ограничивает
// только свои траты. ID пользователя берётся из JWT в Gateway, приходит в Ledger
// метаданными gRPC (x-user-id) и кладётся в ctx запроса. Репозитории и кеш
// читают его из ctx, поэтому сигнатуры их методов от пользователя не зависят.
//
// Пользователь 0 — «без владельца»: консольный режим ledger -demo/-status и тесты.

type userKey struct{}

// WithUser возвращает ctx, в котором операции выполняются от имени пользователя id.
func WithUser(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, userKey{}, id)
}

// UserFrom возвращает пользователя из ctx; 0, если он не задан.
func UserFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(userKey{}).(int64)
	return id
}
