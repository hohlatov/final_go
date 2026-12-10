package api

import (
	"context"
	"net/http"
	"strconv"

	"google.golang.org/grpc/metadata"

	authv1 "gateway/auth/v1"
	"gateway/internal/jwtauth"
)

// TokenVerifier проверяет JWT из заголовка Authorization (реализация — jwtauth.Verifier).
type TokenVerifier interface {
	Verify(token string) (jwtauth.Principal, error)
}

// RegisterRequest — тело POST /api/auth/register.
type RegisterRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

// LoginRequest — тело POST /api/auth/login.
type LoginRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

// UserResponse — пользователь в ответах API (без пароля).
type UserResponse struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	CreatedAt string `json:"created_at"`
}

// TokenResponse — ответ POST /api/auth/login.
type TokenResponse struct {
	AccessToken string       `json:"access_token"`
	TokenType   string       `json:"token_type"`
	ExpiresIn   int64        `json:"expires_in"`
	ExpiresAt   string       `json:"expires_at"`
	User        UserResponse `json:"user"`
}

func newUserResponse(u *authv1.User) UserResponse {
	return UserResponse{ID: u.GetId(), Login: u.GetLogin(), CreatedAt: u.GetCreatedAt()}
}

// register — POST /api/auth/register → AuthService.Register. 201 — пользователь создан,
// 400 — логин или пароль не подходят, 409 — логин занят.
func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var req RegisterRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}
	u, err := h.auth.Register(r.Context(), &authv1.RegisterRequest{Login: req.Login, Password: req.Password})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, newUserResponse(u))
}

// login — POST /api/auth/login → AuthService.Login. 200 — токен, 401 — неверный логин или пароль.
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, err.status, err.msg)
		return
	}
	resp, err := h.auth.Login(r.Context(), &authv1.LoginRequest{Login: req.Login, Password: req.Password})
	if err != nil {
		grpcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, TokenResponse{
		AccessToken: resp.GetAccessToken(),
		TokenType:   resp.GetTokenType(),
		ExpiresIn:   resp.GetExpiresIn(),
		ExpiresAt:   resp.GetExpiresAt(),
		User:        newUserResponse(resp.GetUser()),
	})
}

// UserMetadataKey — метаданные gRPC с ID пользователя для Ledger.
const UserMetadataKey = "x-user-id"

type principalKey struct{}

// PrincipalFrom возвращает пользователя, прошедшего RequireAuth.
func PrincipalFrom(ctx context.Context) (jwtauth.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(jwtauth.Principal)
	return p, ok
}

// RequireAuth пропускает запрос, только если в заголовке Authorization есть
// действительный JWT: "Authorization: Bearer <token>". Иначе — 401 в едином
// JSON-формате и заголовок WWW-Authenticate. Пользователь кладётся в контекст
// запроса (PrincipalFrom) и в исходящие метаданные gRPC (x-user-id), его логин
// попадает в лог запроса.
func RequireAuth(v TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := jwtauth.FromHeader(r.Header.Get("Authorization"))
			var p jwtauth.Principal
			if err == nil {
				p, err = v.Verify(token)
			}
			if err != nil {
				w.Header().Set("WWW-Authenticate", `Bearer realm="cashcraft"`)
				writeError(w, http.StatusUnauthorized, err.Error())
				return
			}
			if info, ok := r.Context().Value(requestLogKey{}).(*requestLog); ok {
				info.user = p.Login
			}
			// Ledger хранит данные отдельно для каждого пользователя: его ID уходит
			// в каждый gRPC-вызов метаданными x-user-id (клиент gRPC берёт их из ctx).
			ctx := context.WithValue(r.Context(), principalKey{}, p)
			ctx = metadata.AppendToOutgoingContext(ctx, UserMetadataKey, strconv.FormatInt(p.UserID, 10))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
