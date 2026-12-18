package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/knadh/listmonk/internal/emailquality"
	_ "github.com/lib/pq"
)

func TestQualityWorkerBatch(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
		CREATE TEMP TABLE subscribers(id int PRIMARY KEY,email text,updated_at timestamptz) ON COMMIT DROP;
		CREATE TEMP TABLE email_quality_jobs(id bigint PRIMARY KEY,finished_at timestamptz) ON COMMIT DROP;
		CREATE TEMP TABLE email_quality_items(job_id bigint,subscriber_id int,email_hash text,result jsonb,checked_at timestamptz,expires_at timestamptz,PRIMARY KEY(job_id,subscriber_id)) ON COMMIT DROP;
		CREATE TEMP TABLE subscriber_email_evidence(subscriber_id int,email_hash text,confirmed_at timestamptz) ON COMMIT DROP;
		CREATE TEMP TABLE bounces(subscriber_id int,type text,source text,meta jsonb,created_at timestamptz DEFAULT now()) ON COMMIT DROP;
		CREATE TEMP TABLE campaign_deliveries(subscriber_id int,status text,retry_email_hash text,claimed_at timestamptz,accepted_at timestamptz) ON COMMIT DROP;
		INSERT INTO subscribers VALUES (1,'one@example.test',now()),(2,'two@example.test',now()),(3,'three@example.test',now());
		INSERT INTO email_quality_jobs(id) VALUES (2),(1),(3);
		INSERT INTO email_quality_items(job_id,subscriber_id,email_hash)
		SELECT 1,id,encode(sha256(convert_to(email,'UTF8')),'hex') FROM subscribers;
		INSERT INTO subscriber_email_evidence SELECT subscriber_id,email_hash,now() FROM email_quality_items WHERE subscriber_id=1;
		INSERT INTO subscriber_email_evidence VALUES (2,'previous',now());
		UPDATE subscribers SET email='changed@example.test' WHERE id=3;
		INSERT INTO email_quality_items(job_id,subscriber_id,email_hash) SELECT 2,subscriber_id,email_hash FROM email_quality_items WHERE subscriber_id=1;
		INSERT INTO bounces(subscriber_id,type,source,meta) VALUES
		(1,'hard','ses','{"bounce":{"bouncedRecipients":[{"status":"5.1.1","emailAddress":"one@example.test"}]}}'),
		(1,'soft','sendgrid','[{"event":"bounce","email":"one@example.test"}]'),
		(1,'hard','sendgrid','[{"event":"bounce","email":"old@example.test"}]'),
		(2,'hard','custom','{"status":550,"email":"old@example.test"}');
		INSERT INTO campaign_deliveries VALUES (1,'accepted','',now()+interval '1 second',now()+interval '2 seconds'),
		(1,'accepted','previous',now(),now()),(1,'accepted','',now()-interval '1 day',now());`)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	check := func(ctx context.Context, addr string, e emailquality.Evidence) emailquality.Result {
		calls.Add(1)
		switch addr {
		case "one@example.test":
			if e != (emailquality.Evidence{Confirmed: true, Hard: 1, Soft: 1, Accepted: 1}) {
				t.Errorf("wrong evidence: %+v", e)
			}
		case "two@example.test":
			if e != (emailquality.Evidence{}) {
				t.Errorf("stale evidence: %+v", e)
			}
			if _, err := tx.Exec(`UPDATE subscribers SET email='during@example.test' WHERE id=2`); err != nil {
				t.Error(err)
			}
		default:
			t.Error("unexpected check of changed address")
		}
		return emailquality.Result{Quality: "risky", DNS: "mx", Reasons: []string{"hard_bounce"}}
	}
	if worked, err := processQualityBatch(t.Context(), tx, check); err != nil || !worked {
		t.Fatalf("first batch: %v, %v", worked, err)
	}
	var ok bool
	err = tx.QueryRow(`SELECT
		(SELECT finished_at IS NOT NULL FROM email_quality_jobs WHERE id=1) AND
		(SELECT count(*)=1 FROM email_quality_items WHERE job_id=1 AND result->>'quality'='risky' AND expires_at=checked_at+interval '7 days') AND
		(SELECT count(*)=2 FROM email_quality_items WHERE job_id=1 AND result='{"quality":"unknown","reasons":["address_changed"]}'::jsonb AND expires_at=checked_at) AND
		(SELECT checked_at IS NULL FROM email_quality_items WHERE job_id=2)`).Scan(&ok)
	if err != nil || !ok || calls.Load() != 2 {
		t.Fatalf("batch mismatch: %v, calls=%d, %v", ok, calls.Load(), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = processQualityBatch(ctx, tx, func(context.Context, string, emailquality.Evidence) emailquality.Result {
		cancel()
		return emailquality.Result{Quality: "safe"}
	})
	if err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
	for _, want := range []bool{true, true, false} {
		worked, err := processQualityBatch(t.Context(), tx, check)
		if err != nil || worked != want {
			t.Fatalf("resume/empty job: %v, %v", worked, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("pending work lost or repeated")
	}
}

func TestQualityWorkerWhitelist(t *testing.T) {
	const private = "private@example.test"
	got := qualityForStorage(emailquality.Result{
		Quality: private, DNS: private, Suggestion: private,
		Reasons: []string{"confirmed", private, "address_changed"},
	})
	b, err := json.Marshal(got)
	if err != nil || strings.Contains(string(b), private) || got.Quality != "unknown" ||
		len(got.Reasons) != 1 || got.Reasons[0] != "confirmed" {
		t.Fatal("non-whitelisted result or invalid quality fallback")
	}
}

func TestQualityWorkerThrottle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var started, done atomic.Int32
		go func() {
			err := runQualityChecks(ctx, 12, func(i int) {
				started.Add(1)
				<-ctx.Done()
				done.Add(1)
			})
			if err != context.Canceled || done.Load() != 4 {
				t.Errorf("expected cancellation after four checks stopped, got %v, %d", err, done.Load())
			}
		}()
		time.Sleep(75 * time.Millisecond)
		synctest.Wait()
		if got := started.Load(); got != 1 {
			t.Fatalf("started %d checks in 75 ms", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := started.Load(); got != 4 {
			t.Fatalf("started %d concurrent checks", got)
		}
		cancel()
	})
}
