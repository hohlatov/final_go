package password

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestBcrypt(t *testing.T) {
	h := Bcrypt{Cost: bcrypt.MinCost}
	hash, err := h.Hash("secret123")
	if err != nil || hash == "secret123" {
		t.Fatalf("хеш %q, %v", hash, err)
	}
	if err := h.Compare(hash, "secret123"); err != nil {
		t.Errorf("верный пароль не прошёл: %v", err)
	}
	if err := h.Compare(hash, "secret124"); err == nil {
		t.Error("неверный пароль прошёл проверку")
	}
	if NewBcrypt().Cost != bcrypt.DefaultCost {
		t.Error("NewBcrypt должен использовать стоимость по умолчанию")
	}
}
