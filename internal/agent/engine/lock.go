package engine

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// keyedMutex is a per-key mutex whose Lock honours ctx.
type keyedMutex struct {
	mu sync.Mutex
	m  map[string]*kmEntry
}

type kmEntry struct {
	ch   chan struct{} // 1-buffered: holding the token = holding the lock
	refs int
}

func newKeyedMutex() *keyedMutex { return &keyedMutex{m: map[string]*kmEntry{}} }

func (k *keyedMutex) lock(ctx context.Context, key string) (func(), error) {
	k.mu.Lock()
	e, ok := k.m[key]
	if !ok {
		e = &kmEntry{ch: make(chan struct{}, 1)}
		k.m[key] = e
	}
	e.refs++
	k.mu.Unlock()

	release := func() {
		k.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
	select {
	case e.ch <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-e.ch
			release()
		})
	}, nil
}

// convLock serialises work on one conversation: an in-process keyed mutex
// (cheap, ctx-aware) plus a Postgres session advisory lock held on a
// dedicated pooled connection for the whole turn, so two replicas cannot
// interleave either. No transaction is held: the connection only carries
// the lock, and every query of the turn runs on the pool.
type convLock struct {
	km   *keyedMutex
	pool *pgxpool.Pool
	sem  chan struct{} // bounds connections parked on locks
}

func newConvLock(pool *pgxpool.Pool) *convLock {
	n := 4
	if pool != nil {
		if m := int(pool.Config().MaxConns) / 2; m > n {
			n = m
		}
	}
	return &convLock{km: newKeyedMutex(), pool: pool, sem: make(chan struct{}, n)}
}

func (l *convLock) lock(ctx context.Context, convID string) (func(), error) {
	unlockKM, err := l.km.lock(ctx, convID)
	if err != nil {
		return nil, err
	}
	if l.pool == nil {
		return unlockKM, nil
	}
	select {
	case l.sem <- struct{}{}:
	case <-ctx.Done():
		unlockKM()
		return nil, ctx.Err()
	}
	conn, err := l.pool.Acquire(ctx)
	if err != nil {
		<-l.sem
		unlockKM()
		return nil, fmt.Errorf("engine: acquire lock conn: %w", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1::int4, hashtext($2))`, store.LockNSConversation, convID); err != nil {
		conn.Release()
		<-l.sem
		unlockKM()
		return nil, fmt.Errorf("engine: advisory lock: %w", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock($1::int4, hashtext($2))`, store.LockNSConversation, convID); err != nil {
				// Closing the session drops every lock it holds.
				_ = conn.Conn().Close(uctx)
			}
			conn.Release()
			<-l.sem
			unlockKM()
		})
	}, nil
}
