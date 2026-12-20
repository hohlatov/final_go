package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ledger/internal/domain"
)

var _ domain.DataVersions = (*Versions)(nil)

// bumpVersion — хвост запросов записи: увеличивает версию данных пользователя
// для строк из CTE saved. Это один SQL-оператор с самой записью, поэтому версия
// меняется в той же транзакции: вместе с данными или никак.
const bumpVersion = `INSERT INTO data_versions (user_id, version) SELECT user_id, 1 FROM saved
	ON CONFLICT (user_id) DO UPDATE SET version = data_versions.version + 1`

// Versions читает версии данных из таблицы data_versions.
type Versions struct {
	db *sql.DB
}

// NewVersions создаёт читателя версий поверх пула соединений.
func NewVersions(db *sql.DB) *Versions { return &Versions{db: db} }

// Version возвращает версию данных пользователя из ctx; 0, если записей ещё не было.
func (v *Versions) Version(ctx context.Context) (int64, error) {
	var version int64
	err := conn(ctx, v.db).QueryRowContext(ctx,
		`SELECT version FROM data_versions WHERE user_id = $1`, domain.UserFrom(ctx)).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("чтение версии данных: %w", err)
	}
	return version, nil
}
