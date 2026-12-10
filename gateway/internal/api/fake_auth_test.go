package api

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	authv1 "gateway/auth/v1"
	"gateway/internal/jwtauth"
)

// testSecret и testVerifier — настоящая проверка JWT (jwtauth) с тестовым секретом.
const testSecret = "test-secret-test-secret-test-secret!"

var testVerifier = func() *jwtauth.Verifier {
	v, err := jwtauth.New(jwtauth.Config{Secret: []byte(testSecret)}, nil)
	if err != nil {
		panic(err)
	}
	return v
}()

// testToken — действительный токен пользователя alice (id 1).
var testToken = signTestToken(time.Hour)

func signTestToken(ttl time.Duration) string {
	now := time.Now()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": jwtauth.DefaultIssuer, "sub": "1", "login": "alice",
		"iat": now.Unix(), "exp": now.Add(ttl).Unix(),
	}).SignedString([]byte(testSecret))
	if err != nil {
		panic(err)
	}
	return s
}

// fakeAuth — подменный gRPC-клиент Auth: один пользователь alice / secret123.
type fakeAuth struct {
	err error
}

var _ authv1.AuthServiceClient = (*fakeAuth)(nil)

func (f *fakeAuth) Register(_ context.Context, in *authv1.RegisterRequest, _ ...grpc.CallOption) (*authv1.User, error) {
	if f.err != nil {
		return nil, f.err
	}
	if in.GetLogin() == "alice" {
		return nil, status.Error(codes.AlreadyExists, "логин уже занят")
	}
	if len(in.GetPassword()) < 8 {
		return nil, status.Error(codes.InvalidArgument, `поле "password": не короче 8 символов`)
	}
	return &authv1.User{Id: 2, Login: in.GetLogin(), CreatedAt: "2025-09-01T12:00:00Z"}, nil
}

func (f *fakeAuth) Login(_ context.Context, in *authv1.LoginRequest, _ ...grpc.CallOption) (*authv1.LoginResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	if in.GetLogin() != "alice" || in.GetPassword() != "secret123" {
		return nil, status.Error(codes.Unauthenticated, "неверный логин или пароль")
	}
	return &authv1.LoginResponse{
		AccessToken: testToken, TokenType: "Bearer", ExpiresIn: 3600, ExpiresAt: "2025-09-01T13:00:00Z",
		User: &authv1.User{Id: 1, Login: "alice", CreatedAt: "2025-09-01T12:00:00Z"},
	}, nil
}

// testHandler — обработчики поверх подменных Ledger и Auth и настоящей проверки JWT.
func testHandler(f *fakeLedger) *Handler {
	return NewHandler(f, &fakeAuth{}, testVerifier)
}

func init() {
	// Проверка, что тестовый токен действительно проходит проверку.
	if _, err := testVerifier.Verify(testToken); err != nil {
		panic(err)
	}
	_ = testing.Short
}
