package cache

import "context"

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)

	Set(ctx context.Context, key string, value []byte) error

	GetMulti(ctx context.Context, keys []string) (map[string][]byte, error)

	SetMulti(ctx context.Context, entries map[string][]byte) error

	Close() error
}
