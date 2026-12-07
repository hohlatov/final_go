package grpcserver

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"ledger/internal/domain"
)

// Сообщения, которые уходят клиенту вместо внутренних подробностей.
const (
	msgInternal       = "internal server error"
	msgBudgetExceeded = "budget exceeded"
)

// toStatus переводит ошибку сервиса в статус gRPC:
//
//   - отмена или дедлайн ctx            → CANCELED / DEADLINE_EXCEEDED;
//   - *domain.ValidationError,
//     domain.ErrInvalidPeriod           → INVALID_ARGUMENT, текст ошибки;
//   - domain.ErrBudgetExceeded          → FAILED_PRECONDITION, текст с подробностями;
//   - всё остальное (БД недоступна и т. п.) → INTERNAL без подробностей,
//     настоящая причина — в лог Ledger.
//
// Отмена проверяется первой: при таймауте драйвер БД возвращает свою ошибку,
// но причина одна — истёк дедлайн, переданный Gateway.
func (s *Server) toStatus(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return status.FromContextError(ctxErr).Err()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return status.FromContextError(err).Err()
	}

	var ve *domain.ValidationError
	switch {
	case errors.As(err, &ve), errors.Is(err, domain.ErrInvalidPeriod):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, domain.ErrBudgetExceeded):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		s.log.Printf("ledger: внутренняя ошибка: %v", err)
		return status.Error(codes.Internal, msgInternal)
	}
}

// importErrorMessage — текст отказа по элементу пакета, по тем же правилам,
// что и у одиночного AddTransaction: подробности превышения бюджета и
// внутренние ошибки — только в лог.
func (s *Server) importErrorMessage(err error) string {
	var ve *domain.ValidationError
	switch {
	case errors.As(err, &ve):
		return err.Error()
	case errors.Is(err, domain.ErrBudgetExceeded):
		s.log.Printf("ledger: транзакция из пакета отклонена: %v", err)
		return msgBudgetExceeded
	default:
		s.log.Printf("ledger: внутренняя ошибка при импорте элемента: %v", err)
		return msgInternal
	}
}
