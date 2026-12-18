package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// 锁只属于当前 PostgreSQL 会话。不要在连接断开后用新会话继续旧调度器。
func lockCampaignScheduler(conn *sql.Conn) error {
	var acquired bool
	if err := conn.QueryRowContext(context.Background(), `SELECT pg_try_advisory_lock(1819111021, 1)`).Scan(&acquired); err != nil {
		return err
	}
	if !acquired {
		return errors.New("campaign scheduler already running; use --passive on additional instances")
	}
	return nil
}

func monitorCampaignScheduler(conn *sql.Conn) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for range t.C {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := conn.PingContext(ctx)
		cancel()
		if err != nil {
			lo.Fatalf("lost campaign scheduler connection: %v", err)
		}
	}
}
