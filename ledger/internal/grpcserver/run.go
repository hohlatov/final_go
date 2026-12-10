package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"ledger/internal/domain"
	"ledger/internal/service"
	ledgerv1 "ledger/ledger/v1"
)

// Значения по умолчанию для настроек из окружения.
const (
	DefaultPort            = "50051"
	DefaultShutdownTimeout = 10 * time.Second
	// DefaultReadyInterval — как часто проверяется доступность PostgreSQL для health-статуса.
	DefaultReadyInterval = 5 * time.Second
)

// ServiceName — имя сервиса в gRPC Health Checking Protocol.
var ServiceName = ledgerv1.LedgerService_ServiceDesc.ServiceName // "ledger.v1.LedgerService"

// Config — настройки gRPC-сервера.
type Config struct {
	Port            string        // GRPC_PORT, по умолчанию 50051; сервер слушает 0.0.0.0:<Port>
	ShutdownTimeout time.Duration // SHUTDOWN_TIMEOUT: сколько ждать завершения активных вызовов
	ReadyInterval   time.Duration // период проверки БД для health-статуса
}

// Addr — адрес прослушивания: все интерфейсы, порт из конфигурации.
func (c Config) Addr() string { return "0.0.0.0:" + c.Port }

// ConfigFromEnv читает GRPC_PORT и SHUTDOWN_TIMEOUT.
func ConfigFromEnv() (Config, error) {
	cfg := Config{Port: DefaultPort, ShutdownTimeout: DefaultShutdownTimeout, ReadyInterval: DefaultReadyInterval}

	if v := strings.TrimSpace(os.Getenv("GRPC_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 65535 {
			return Config{}, fmt.Errorf("GRPC_PORT должна быть номером порта 0–65535, получено %q", v)
		}
		cfg.Port = v
	}
	if v := strings.TrimSpace(os.Getenv("SHUTDOWN_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("SHUTDOWN_TIMEOUT должна быть положительной длительностью, например 10s, получено %q", v)
		}
		cfg.ShutdownTimeout = d
	}
	return cfg, nil
}

// NewGRPCServer собирает *grpc.Server: LedgerService, health-сервис и reflection
// (чтобы сервер можно было исследовать grpcurl). Возвращает и health-сервер,
// чтобы вызывающий управлял статусом готовности.
func NewGRPCServer(svc service.Service) (*grpc.Server, *health.Server) {
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(recoverInterceptor, userInterceptor, logInterceptor))
	ledgerv1.RegisterLedgerServiceServer(srv, New(svc))

	hs := health.NewServer()
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)
	return srv, hs
}

// Run запускает gRPC-сервер на cfg.Addr() и работает, пока не отменён ctx.
//
// Готовность: пока ping (проверка PostgreSQL) успешен, health-статус SERVING,
// иначе NOT_SERVING. Gateway смотрит на этот статус в своём /ready.
//
// Корректное завершение по отмене ctx (SIGINT/SIGTERM в main):
//  1. health-статус переводится в NOT_SERVING — новые проверки готовности не проходят;
//  2. GracefulStop: новые вызовы не принимаются, активные дорабатывают;
//  3. если они не уложились в cfg.ShutdownTimeout — Stop обрывает их.
//
// onReady (если не nil) получает фактический адрес — для тестов с портом 0.
func Run(ctx context.Context, cfg Config, svc service.Service, ping func(context.Context) error, onReady func(net.Addr)) error {
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = DefaultShutdownTimeout
	}
	if cfg.ReadyInterval <= 0 {
		cfg.ReadyInterval = DefaultReadyInterval
	}

	lis, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return fmt.Errorf("gRPC-сервер не может слушать %s: %w", cfg.Addr(), err)
	}

	srv, hs := NewGRPCServer(svc)
	setServing(hs, healthpb.HealthCheckResponse_SERVING)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()

	log.Printf("Ledger: gRPC-сервер слушает %s (сервис %s)", lis.Addr(), ServiceName)
	if onReady != nil {
		onReady(lis.Addr())
	}

	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		watchReadiness(watchCtx, hs, ping, cfg.ReadyInterval)
	}()
	defer func() { stopWatch(); <-watchDone }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Printf("Ledger: получен сигнал остановки, health → NOT_SERVING, ждём активные вызовы (до %s)", cfg.ShutdownTimeout)
	hs.Shutdown()

	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
		log.Println("Ledger: gRPC-сервер остановлен")
	case <-time.After(cfg.ShutdownTimeout):
		log.Printf("Ledger: активные вызовы не завершились за %s, остановка принудительная", cfg.ShutdownTimeout)
		srv.Stop()
		<-stopped
	}
	return nil
}

// setServing задаёт статус и для всего сервера (""), и для LedgerService.
func setServing(hs *health.Server, st healthpb.HealthCheckResponse_ServingStatus) {
	hs.SetServingStatus("", st)
	hs.SetServingStatus(ServiceName, st)
}

// watchReadiness раз в interval проверяет БД и меняет health-статус.
// В лог пишутся только переходы, а не каждая проверка.
func watchReadiness(ctx context.Context, hs *health.Server, ping func(context.Context) error, interval time.Duration) {
	if ping == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	ready := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pingCtx, cancel := context.WithTimeout(ctx, interval)
		err := ping(pingCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		switch {
		case err != nil && ready:
			log.Printf("Ledger: PostgreSQL недоступен (%v), health → NOT_SERVING", err)
			setServing(hs, healthpb.HealthCheckResponse_NOT_SERVING)
		case err == nil && !ready:
			log.Println("Ledger: PostgreSQL снова доступен, health → SERVING")
			setServing(hs, healthpb.HealthCheckResponse_SERVING)
		}
		ready = err == nil
	}
}

// UserMetadataKey — метаданные gRPC с ID пользователя. Gateway берёт его из
// проверенного JWT и передаёт с каждым вызовом прикладных методов.
const UserMetadataKey = "x-user-id"

// userInterceptor кладёт пользователя из метаданных x-user-id в ctx
// (domain.WithUser): репозитории и кеш работают с его данными. Без метаданных —
// пользователь 0. Ledger доверяет Gateway: порт Ledger не публикуется наружу,
// в него ходит только Gateway внутри сети compose.
func userInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(UserMetadataKey); len(v) > 0 {
			id, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil || id < 0 {
				return nil, status.Errorf(codes.InvalidArgument, "метаданные %s: ожидается ID пользователя, получено %q", UserMetadataKey, v[0])
			}
			ctx = domain.WithUser(ctx, id)
		}
	}
	return handler(ctx, req)
}

// logInterceptor пишет в лог каждый вызов: метод, код ответа, длительность.
// Так в `docker compose logs ledger` видно, что запросы Gateway идут по gRPC.
// Проверки здоровья не логируются: Docker делает их каждые несколько секунд.
func logInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	start := time.Now()
	resp, err := handler(ctx, req)
	if !strings.HasPrefix(info.FullMethod, "/grpc.health.") {
		log.Printf("grpc %s %s %s user=%d", info.FullMethod, status.Code(err), time.Since(start).Round(time.Microsecond), domain.UserFrom(ctx))
	}
	return resp, err
}

// recoverInterceptor превращает панику обработчика в INTERNAL, чтобы она не уронила процесс.
func recoverInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("ledger: паника в %s: %v", info.FullMethod, p)
			resp, err = nil, status.Error(codes.Internal, msgInternal)
		}
	}()
	return handler(ctx, req)
}

// Probe проверяет health-статус сервера по адресу addr: nil — SERVING.
// Используется командой `ledger -healthcheck` (healthcheck в docker-compose).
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
		return errors.New("статус " + resp.GetStatus().String())
	}
	return nil
}
