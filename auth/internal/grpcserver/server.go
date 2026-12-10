// Package grpcserver — транспортный слой Auth: gRPC-сервер AuthService,
// перевод доменных ошибок в статусы gRPC, health-сервис и запуск.
package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	authv1 "auth/auth/v1"
	"auth/internal/domain"
	"auth/internal/service"
)

// ServiceName — имя сервиса в gRPC Health Checking Protocol.
var ServiceName = authv1.AuthService_ServiceDesc.ServiceName // "auth.v1.AuthService"

const msgInternal = "internal server error"

// Server реализует authv1.AuthServiceServer.
type Server struct {
	authv1.UnimplementedAuthServiceServer
	svc service.Service
}

var _ authv1.AuthServiceServer = (*Server)(nil)

// New создаёт сервер поверх сервиса.
func New(svc service.Service) *Server {
	if svc == nil {
		panic("grpcserver.New: сервис не передан")
	}
	return &Server{svc: svc}
}

func (s *Server) Register(ctx context.Context, req *authv1.RegisterRequest) (*authv1.User, error) {
	u, err := s.svc.Register(ctx, req.GetLogin(), req.GetPassword())
	if err != nil {
		return nil, toStatus(ctx, err)
	}
	log.Printf("auth: зарегистрирован пользователь %q (id %d)", u.Login, u.ID)
	return userToProto(u), nil
}

func (s *Server) Login(ctx context.Context, req *authv1.LoginRequest) (*authv1.LoginResponse, error) {
	tok, u, err := s.svc.Login(ctx, req.GetLogin(), req.GetPassword())
	if err != nil {
		if errors.Is(err, domain.ErrInvalidCredentials) {
			log.Printf("auth: неудачный вход для %q", domain.NormalizeLogin(req.GetLogin()))
		}
		return nil, toStatus(ctx, err)
	}
	log.Printf("auth: выдан токен пользователю %q (id %d) до %s", u.Login, u.ID, tok.ExpiresAt.Format(time.RFC3339))
	return &authv1.LoginResponse{
		AccessToken: tok.Value,
		TokenType:   "Bearer",
		ExpiresIn:   int64(time.Until(tok.ExpiresAt).Round(time.Second).Seconds()),
		ExpiresAt:   tok.ExpiresAt.UTC().Format(time.RFC3339),
		User:        userToProto(u),
	}, nil
}

func userToProto(u domain.User) *authv1.User {
	return &authv1.User{Id: u.ID, Login: u.Login, CreatedAt: u.CreatedAt.UTC().Format(time.RFC3339)}
}

// toStatus переводит доменные ошибки в коды gRPC:
// ValidationError → INVALID_ARGUMENT, ErrLoginTaken → ALREADY_EXISTS,
// ErrInvalidCredentials → UNAUTHENTICATED, остальное → INTERNAL (причина — в лог).
func toStatus(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return status.FromContextError(ctxErr).Err()
	}
	var ve *domain.ValidationError
	switch {
	case errors.As(err, &ve):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, domain.ErrLoginTaken):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, domain.ErrInvalidCredentials):
		return status.Error(codes.Unauthenticated, err.Error())
	default:
		log.Printf("auth: внутренняя ошибка: %v", err)
		return status.Error(codes.Internal, msgInternal)
	}
}

// NewGRPCServer собирает *grpc.Server: AuthService, health и reflection.
func NewGRPCServer(svc service.Service) (*grpc.Server, *health.Server) {
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(recoverInterceptor, logInterceptor))
	authv1.RegisterAuthServiceServer(srv, New(svc))
	hs := health.NewServer()
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)
	return srv, hs
}

// Run слушает addr и обслуживает вызовы до отмены ctx, затем останавливается
// корректно: health → NOT_SERVING, GracefulStop не дольше shutdownTimeout.
func Run(ctx context.Context, addr string, svc service.Service, shutdownTimeout time.Duration, onReady func(net.Addr)) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gRPC-сервер не может слушать %s: %w", addr, err)
	}
	srv, hs := NewGRPCServer(svc)
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	hs.SetServingStatus(ServiceName, healthpb.HealthCheckResponse_SERVING)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()
	log.Printf("Auth: gRPC-сервер слушает %s (сервис %s)", lis.Addr(), ServiceName)
	if onReady != nil {
		onReady(lis.Addr())
	}

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}
	log.Printf("Auth: остановка, ждём активные вызовы (до %s)", shutdownTimeout)
	hs.Shutdown()
	stopped := make(chan struct{})
	go func() { srv.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(shutdownTimeout):
		srv.Stop()
		<-stopped
	}
	log.Println("Auth: gRPC-сервер остановлен")
	return nil
}

// Probe проверяет health-статус сервера по адресу addr (для `auth -healthcheck`).
func Probe(ctx context.Context, addr string) error {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{Service: ServiceName})
	if err != nil {
		return err
	}
	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("статус %s", resp.GetStatus())
	}
	return nil
}

// logInterceptor пишет метод, код ответа и длительность. Пароли не логируются.
func logInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	start := time.Now()
	resp, err := handler(ctx, req)
	if !strings.HasPrefix(info.FullMethod, "/grpc.health.") {
		log.Printf("grpc %s %s %s", info.FullMethod, status.Code(err), time.Since(start).Round(time.Microsecond))
	}
	return resp, err
}

func recoverInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("auth: паника в %s: %v", info.FullMethod, p)
			resp, err = nil, status.Error(codes.Internal, msgInternal)
		}
	}()
	return handler(ctx, req)
}
