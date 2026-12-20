// Package cache — ключ-значение кеш поверх Redis с хранением значений в JSON.
//
// Кеш не должен мешать основной работе: клиент создаётся, даже если Redis
// сейчас недоступен (соединение восстановится само), а каждая операция
// ограничена своим коротким дедлайном, поэтому зависший Redis не задерживает
// запросы дольше OpTimeout на операцию.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// OpTimeout — сколько ждать одну операцию с Redis.
const OpTimeout = 250 * time.Millisecond

// Config — настройки подключения к Redis.
type Config struct {
	Addr     string
	DB       int
	Password string
}

// ConfigFromEnv читает REDIS_ADDR (по умолчанию localhost:6379),
// REDIS_DB (по умолчанию 0) и REDIS_PASSWORD (необязательно).
func ConfigFromEnv() (Config, error) {
	cfg := Config{Addr: "localhost:6379", Password: os.Getenv("REDIS_PASSWORD")}
	if v := os.Getenv("REDIS_ADDR"); v != "" {
		cfg.Addr = v
	}
	if v := os.Getenv("REDIS_DB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("REDIS_DB должна быть неотрицательным целым числом, получено %q", v)
		}
		cfg.DB = n
	}
	return cfg, nil
}

// Cache — клиент кеша.
type Cache struct {
	rdb  *redis.Client
	addr string
}

// Open создаёт клиента. Соединение устанавливается при первой операции,
// поэтому недоступный Redis — не ошибка: проверить связь можно через Ping.
func Open(cfg Config) *Cache {
	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		DB:           cfg.DB,
		Password:     cfg.Password,
		DialTimeout:  OpTimeout,
		ReadTimeout:  OpTimeout,
		WriteTimeout: OpTimeout,
		// Без повторов: кешу выгоднее сразу сходить в БД, чем ждать Redis.
		MaxRetries:    -1,
		DialerRetries: 1,
		// Дедлайн ctx ограничивает и чтение из сокета, и ожидание соединения.
		ContextTimeoutEnabled: true,
	})
	return New(rdb)
}

// New оборачивает готовый клиент (используется в Open и тестах).
func New(rdb *redis.Client) *Cache {
	rdb.AddHook(durationHook{})
	return &Cache{rdb: rdb, addr: rdb.Options().Addr}
}

// Ping проверяет, что Redis отвечает.
func (c *Cache) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, OpTimeout)
	defer cancel()
	if err := c.rdb.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("Redis %s не отвечает: %w", c.addr, err)
	}
	return nil
}

// GetJSON читает значение по ключу и раскладывает JSON в dst.
// Возвращает false без ошибки, если ключа нет (cache miss).
func (c *Cache) GetJSON(ctx context.Context, key string, dst any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, OpTimeout)
	defer cancel()
	data, err := c.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return false, fmt.Errorf("повреждённое значение в кеше %q: %w", key, err)
	}
	return true, nil
}

// SetJSON сохраняет v в JSON по ключу с временем жизни ttl.
func (c *Cache) SetJSON(ctx context.Context, key string, v any, ttl time.Duration) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, OpTimeout)
	defer cancel()
	return c.rdb.Set(ctx, key, data, ttl).Err()
}

// TTL возвращает оставшееся время жизни ключа (для логов и тестов).
func (c *Cache) TTL(ctx context.Context, key string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, OpTimeout)
	defer cancel()
	return c.rdb.TTL(ctx, key).Result()
}

// Close закрывает соединение.
func (c *Cache) Close() error { return c.rdb.Close() }
