package service

import (
	"log"
	"time"
)

// DefaultHeartbeatInterval — как часто во время расчёта отчёта пишется
// сообщение «идёт расчёт».
const DefaultHeartbeatInterval = 300 * time.Millisecond

// Option — необязательная настройка сервиса для New.
type Option func(*ledger)

// WithLogger задаёт логгер сервиса (по умолчанию log.Default()).
func WithLogger(l *log.Logger) Option {
	return func(s *ledger) {
		if l != nil {
			s.log = l
		}
	}
}

// WithHeartbeatInterval задаёт интервал heartbeat при расчёте отчёта.
// Значения ≤ 0 игнорируются.
func WithHeartbeatInterval(d time.Duration) Option {
	return func(s *ledger) {
		if d > 0 {
			s.heartbeat = d
		}
	}
}
