package cache

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const cacheOpTimeout = 1 * time.Second

type Cache struct {
	rdb       *redis.Client
	ctx       context.Context
	opTimeout time.Duration
}

func New(redisURL string) (*Cache, error) {
	var opts *redis.Options
	parsed, err := redis.ParseURL(redisURL)
	if err != nil {
		opts = &redis.Options{Addr: redisURL}
	} else {
		opts = parsed
	}

	// Let per-operation context deadlines bound socket reads and writes.
	opts.ContextTimeoutEnabled = true

	rdb := redis.NewClient(opts)
	ctx := context.Background()
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := rdb.Ping(pingCtx).Result(); err != nil {
		log.Printf("[cache] WARNING: Redis ping failed at startup (%v); continuing without cache until Redis recovers", err)
	}
	return &Cache{rdb: rdb, ctx: ctx, opTimeout: cacheOpTimeout}, nil
}

func (c *Cache) timeout() time.Duration {
	if c.opTimeout > 0 {
		return c.opTimeout
	}
	return cacheOpTimeout
}

func (c *Cache) Get(key string) ([]byte, bool) {
	if c == nil || c.rdb == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout())
	defer cancel()
	val, err := c.rdb.Get(ctx, key).Bytes()
	if err != nil {
		return nil, false
	}
	return val, true
}

func (c *Cache) Set(key string, data []byte, ttl time.Duration) {
	if c == nil || c.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout())
	defer cancel()
	_ = c.rdb.Set(ctx, key, data, ttl).Err()
}

// IncrDailyCount increments a per-chat counter for the current UTC day and
// returns the new count starting at 1. Returns 0 if Redis is unavailable.
func (c *Cache) IncrDailyCount(prefix string, id int64) int64 {
	if c == nil || c.rdb == nil {
		return 0
	}
	day := time.Now().UTC().Format("2006-01-02")
	key := prefix + ":" + day + ":" + strconv.FormatInt(id, 10)
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout())
	defer cancel()
	n, err := c.rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0
	}
	if n == 1 {
		_ = c.rdb.Expire(ctx, key, 25*time.Hour).Err()
	}
	return n
}

func (c *Cache) Close() error {
	return c.rdb.Close()
}

// Stats holds aggregate download metrics stored in Redis.
type Stats struct {
	TotalDownloads  int64            `json:"total_downloads"`
	TotalBytes      int64            `json:"total_bytes"`
	ByPlatform      map[string]int64 `json:"by_platform"`
	BytesByPlatform map[string]int64 `json:"bytes_by_platform"`
	ByKind          map[string]int64 `json:"by_kind"`
	Daily           map[string]int64 `json:"daily"`
}

const (
	statsTotalsKey        = "saveit:stats:totals"
	statsPlatformsKey     = "saveit:stats:platforms"
	statsPlatformBytesKey = "saveit:stats:platform_bytes"
	statsKindsKey         = "saveit:stats:kinds"
	statsDailyKey         = "saveit:stats:daily"
)

// RecordDownload increments aggregate Redis counters for a completed download.
// Errors are ignored so stats never disrupt downloads.
func (c *Cache) RecordDownload(platform, kind string, size int64) {
	if c == nil || c.rdb == nil {
		return
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if platform == "" {
		platform = "other"
	}
	if kind == "" {
		kind = "video"
	}
	day := time.Now().UTC().Format("2006-01-02")

	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()

	pipe := c.rdb.Pipeline()
	pipe.HIncrBy(ctx, statsTotalsKey, "downloads", 1)
	if size > 0 {
		pipe.HIncrBy(ctx, statsTotalsKey, "bytes", size)
		pipe.HIncrBy(ctx, statsPlatformBytesKey, platform, size)
	}
	pipe.HIncrBy(ctx, statsPlatformsKey, platform, 1)
	pipe.HIncrBy(ctx, statsKindsKey, kind, 1)
	pipe.HIncrBy(ctx, statsDailyKey, day, 1)
	_, _ = pipe.Exec(ctx)
}

// GetStats returns aggregate download metrics from Redis.
func (c *Cache) GetStats() (*Stats, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()

	pipe := c.rdb.Pipeline()
	totalsCmd := pipe.HGetAll(ctx, statsTotalsKey)
	platCmd := pipe.HGetAll(ctx, statsPlatformsKey)
	platBytesCmd := pipe.HGetAll(ctx, statsPlatformBytesKey)
	kindsCmd := pipe.HGetAll(ctx, statsKindsKey)
	dailyCmd := pipe.HGetAll(ctx, statsDailyKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}

	totals := parseIntMap(totalsCmd.Val())
	return &Stats{
		TotalDownloads:  totals["downloads"],
		TotalBytes:      totals["bytes"],
		ByPlatform:      parseIntMap(platCmd.Val()),
		BytesByPlatform: parseIntMap(platBytesCmd.Val()),
		ByKind:          parseIntMap(kindsCmd.Val()),
		Daily:           parseIntMap(dailyCmd.Val()),
	}, nil
}

func parseIntMap(m map[string]string) map[string]int64 {
	out := make(map[string]int64, len(m))
	for k, v := range m {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			out[k] = n
		}
	}
	return out
}
