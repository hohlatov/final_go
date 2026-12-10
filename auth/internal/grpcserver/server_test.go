package grpcserver

import (
	"context"
	"io"
	"log"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	authv1 "auth/auth/v1"
	"auth/internal/password"
	"auth/internal/repository/memory"
	"auth/internal/service"
	"auth/internal/token"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	m.Run()
}

func newClient(t *testing.T) authv1.AuthServiceClient {
	t.Helper()
	issuer, _ := token.NewIssuer(token.Config{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Hour})
	svc, err := service.New(memory.NewUsers(), password.Bcrypt{Cost: bcrypt.MinCost}, issuer)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	srv, _ := NewGRPCServer(svc)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return authv1.NewAuthServiceClient(conn)
}

func TestAuthService(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	u, err := c.Register(ctx, &authv1.RegisterRequest{Login: "alice", Password: "secret123"})
	if err != nil || u.GetId() != 1 || u.GetLogin() != "alice" || u.GetCreatedAt() == "" {
		t.Fatalf("Register: %v, %v", u, err)
	}

	resp, err := c.Login(ctx, &authv1.LoginRequest{Login: "alice", Password: "secret123"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if resp.GetAccessToken() == "" || resp.GetTokenType() != "Bearer" || resp.GetExpiresIn() <= 3500 || resp.GetUser().GetLogin() != "alice" {
		t.Errorf("ответ Login %v", resp)
	}

	tests := []struct {
		name string
		call func() error
		code codes.Code
	}{
		{"повторная регистрация", func() error {
			_, err := c.Register(ctx, &authv1.RegisterRequest{Login: "ALICE", Password: "secret123"})
			return err
		}, codes.AlreadyExists},
		{"некорректный пароль", func() error {
			_, err := c.Register(ctx, &authv1.RegisterRequest{Login: "bob", Password: "1"})
			return err
		}, codes.InvalidArgument},
		{"неверный пароль", func() error {
			_, err := c.Login(ctx, &authv1.LoginRequest{Login: "alice", Password: "nope-nope"})
			return err
		}, codes.Unauthenticated},
		{"нет пользователя", func() error {
			_, err := c.Login(ctx, &authv1.LoginRequest{Login: "carol", Password: "secret123"})
			return err
		}, codes.Unauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := status.Code(tt.call()); got != tt.code {
				t.Errorf("код %s, ожидался %s", got, tt.code)
			}
		})
	}
}
