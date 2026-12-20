// Package authclient — gRPC-клиент сервиса Auth для Gateway.
package authclient

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	authv1 "gateway/auth/v1"
)

// ServiceName — имя сервиса Auth в health-протоколе.
var ServiceName = authv1.AuthService_ServiceDesc.ServiceName // "auth.v1.AuthService"

// Client — клиент AuthService и проверка готовности поверх одного подключения.
type Client struct {
	authv1.AuthServiceClient

	addr   string
	conn   *grpc.ClientConn
	health healthpb.HealthClient
}

// New создаёт клиент для addr (auth:50052 в compose). Подключение ленивое.
func New(addr string, opts ...grpc.DialOption) (*Client, error) {
	opts = append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDisableServiceConfig(), // без TXT-запросов в DNS
	}, opts...)
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("некорректный AUTH_ADDR %q: %w", addr, err)
	}
	return &Client{
		AuthServiceClient: authv1.NewAuthServiceClient(conn),
		addr:              addr,
		conn:              conn,
		health:            healthpb.NewHealthClient(conn),
	}, nil
}

// Ready проверяет, что Auth отвечает статусом SERVING.
func (c *Client) Ready(ctx context.Context) error {
	resp, err := c.health.Check(ctx, &healthpb.HealthCheckRequest{Service: ServiceName})
	if err != nil {
		return fmt.Errorf("Auth %s недоступен: %w", c.addr, err)
	}
	if st := resp.GetStatus(); st != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("Auth %s не готов: статус %s", c.addr, st)
	}
	return nil
}

// Close закрывает подключение.
func (c *Client) Close() error { return c.conn.Close() }
