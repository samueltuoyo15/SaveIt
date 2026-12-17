package cache

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestGetAndSetRespectTimeoutOnStalledRedis(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// Accept connections and hold them open without replying to simulate a stalled Redis.
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				<-done
			}(conn)
		}
	}()

	rdb := redis.NewClient(&redis.Options{
		Addr:                  ln.Addr().String(),
		ReadTimeout:           10 * time.Second,
		MaxRetries:            1,
		ContextTimeoutEnabled: true,
	})
	defer rdb.Close()

	c := &Cache{
		rdb:       rdb,
		ctx:       context.Background(),
		opTimeout: 150 * time.Millisecond,
	}

	start := time.Now()
	if _, ok := c.Get("test-key"); ok {
		t.Fatal("expected cache miss on stalled Redis")
	}
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Fatalf("Get took %v, expected <= 1s", elapsed)
	}

	start = time.Now()
	c.Set("test-key", []byte("value"), time.Minute)
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Fatalf("Set took %v, expected <= 1s", elapsed)
	}
}
