// Package password — хеширование паролей bcrypt (реализация domain.PasswordHasher).
package password

import "golang.org/x/crypto/bcrypt"

// Bcrypt хеширует пароли с заданной стоимостью.
type Bcrypt struct{ Cost int }

// NewBcrypt — bcrypt со стоимостью по умолчанию (10).
func NewBcrypt() Bcrypt { return Bcrypt{Cost: bcrypt.DefaultCost} }

func (b Bcrypt) Hash(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), b.Cost)
	return string(h), err
}

func (b Bcrypt) Compare(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}
