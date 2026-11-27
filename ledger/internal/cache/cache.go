// Package cache — ключ-значение кеш поверх Redis с хранением значений в JSON.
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
	rdb *redis.Client
}

// Open подключается к Redis и проверяет соединение через PING.
func Open(ctx context.Context, cfg Config) (*Cache, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		DB:           cfg.DB,
		Password:     cfg.Password,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  time.Second,
		WriteTimeout: time.Second,
	})
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("Redis %s не отвечает: %w", cfg.Addr, err)
	}
	return &Cache{rdb: rdb}, nil
}

// New оборачивает готовый клиент (используется в тестах).
func New(rdb *redis.Client) *Cache { return &Cache{rdb: rdb} }

// GetJSON читает значение по ключу и раскладывает JSON в dst.
// Возвращает false без ошибки, если ключа нет (cache miss).
func (c *Cache) GetJSON(ctx context.Context, key string, dst any) (bool, error) {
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
	return c.rdb.Set(ctx, key, data, ttl).Err()
}

// Del удаляет ключи.
func (c *Cache) Del(ctx context.Context, keys ...string) error {
	return c.rdb.Del(ctx, keys...).Err()
}

// DelPrefix удаляет все ключи с указанным префиксом (через SCAN, без блокировки Redis).
func (c *Cache) DelPrefix(ctx context.Context, prefix string) error {
	iter := c.rdb.Scan(ctx, 0, prefix+"*", 100).Iterator()
	var keys []string
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	return c.Del(ctx, keys...)
}

// TTL возвращает оставшееся время жизни ключа (для логов и тестов).
func (c *Cache) TTL(ctx context.Context, key string) (time.Duration, error) {
	return c.rdb.TTL(ctx, key).Result()
}

// Close закрывает соединение.
func (c *Cache) Close() error { return c.rdb.Close() }
