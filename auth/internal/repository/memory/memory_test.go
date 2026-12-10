package memory

import (
	"testing"

	"auth/internal/repository/repotest"
)

func TestUsers(t *testing.T) { repotest.Run(t, NewUsers(), "alice") }
