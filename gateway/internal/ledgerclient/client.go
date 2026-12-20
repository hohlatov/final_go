// Package ledgerclient — gRPC-клиент Ledger для Gateway (ДЗ 12).
//
// Gateway больше не содержит кода Ledger: вся бизнес-логика вызывается по
// gRPC через сгенерированный клиент gateway/ledger/v1. Пакет создаёт
// подключение по LEDGER_ADDR, проверяет готовность Ledger через стандартный
// gRPC Health Checking Protocol и пишет в лог, когда подключение установлено.
package ledgerclient

import (
	"context"
	"fmt"
	"log"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	ledgerv1 "gateway/ledger/v1"
)

// ServiceName — имя сервиса Ledger в health-протоколе.
var ServiceName = ledgerv1.LedgerService_ServiceDesc.ServiceName // "ledger.v1.LedgerService"

// MaxResponseBytes — максимальный размер ответа Ledger (выгрузка CSV).
const MaxResponseBytes = 64 << 20

// Client — клиент LedgerService и проверка готовности поверх одного подключения.
type Client struct {
	ledgerv1.LedgerServiceClient

	addr   string
	conn   *grpc.ClientConn
	health healthpb.HealthClient
}

// New создаёт клиент для addr (например, ledger:50051 в compose или
// localhost:50051 локально). Подключение ленивое: соединение устанавливается
// при первом вызове или WatchConnection, поэтому Gateway стартует, даже если
// Ledger ещё не готов, — это видно по /ready.
//
// opts добавляются к настройкам по умолчанию (тесты передают bufconn-диалер).
func New(addr string, opts ...grpc.DialOption) (*Client, error) {
	opts = append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		// Service config из DNS (TXT) не используется, а медленный DNS задерживал бы подключение.
		grpc.WithDisableServiceConfig(),
		// Выгрузка CSV может быть больше лимита gRPC по умолчанию (4 МБ).
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxResponseBytes)),
	}, opts...)
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("некорректный LEDGER_ADDR %q: %w", addr, err)
	}
	return &Client{
		LedgerServiceClient: ledgerv1.NewLedgerServiceClient(conn),
		addr:                addr,
		conn:                conn,
		health:              healthpb.NewHealthClient(conn),
	}, nil
}

// Addr — адрес Ledger, с которым работает клиент.
func (c *Client) Addr() string { return c.addr }

// Ready проверяет, что Ledger доступен и сообщает статус SERVING
// (он сам переходит в NOT_SERVING, если потерял PostgreSQL или останавливается).
func (c *Client) Ready(ctx context.Context) error {
	resp, err := c.health.Check(ctx, &healthpb.HealthCheckRequest{Service: ServiceName})
	if err != nil {
		return fmt.Errorf("Ledger %s недоступен: %w", c.addr, err)
	}
	if st := resp.GetStatus(); st != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("Ledger %s не готов: статус %s", c.addr, st)
	}
	return nil
}

// WatchConnection начинает подключение и пишет в лог его изменения:
// «подключено», «Ledger недоступен, переподключение». Работает до отмены ctx.
//
// Когда Ledger закрывает соединение (перезапуск, остановка), gRPC переводит
// канал в IDLE и ждёт следующего вызова. Здесь переподключение начинается
// сразу, чтобы в логе было видно, доступен ли Ledger.
func (c *Client) WatchConnection(ctx context.Context) {
	c.conn.Connect()
	var logged connectivity.State = -1
	for {
		s := c.conn.GetState()
		switch {
		case s == connectivity.Ready && logged != connectivity.Ready:
			log.Printf("Gateway: подключено к Ledger %s (gRPC)", c.addr)
			logged = s
		case s == connectivity.TransientFailure && logged != connectivity.TransientFailure:
			log.Printf("Gateway: Ledger %s недоступен, gRPC переподключается", c.addr)
			logged = s
		case s == connectivity.Idle:
			c.conn.Connect()
		}
		if !c.conn.WaitForStateChange(ctx, s) {
			return // ctx отменён
		}
	}
}

// Close закрывает подключение.
func (c *Client) Close() error { return c.conn.Close() }
