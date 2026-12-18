package subimporter

import (
	"database/sql"
	"os"
	"strings"
	"testing"
)

func TestImportHistoryPrivacy(t *testing.T) {
	im := New(Options{}, nil, importerI18n(t))
	s := importerSession(t, im, SessionOpt{})
	data := "email,attributes,private-header\ninvalid,private-value,1\nprivate@example.invalid,{bad,2\n"
	if err := s.LoadCSV(importerFile(t, "sample.csv", []byte(data)), ','); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(im.GetLogs(0)), "private") {
		t.Fatal("import log includes raw CSV data")
	}
}

func TestImportHistoryCSVRows(t *testing.T) {
	im := New(Options{}, nil, importerI18n(t))
	s := importerSession(t, im, SessionOpt{})
	data := "email,name\n\na@example.invalid,\"two\nlines\"\ninvalid,b\nextra,c,d\nmissing\nb@example.invalid,\x00\n"
	if err := s.LoadCSV(importerFile(t, "sample.csv", []byte(data)), ','); err != nil {
		t.Fatal(err)
	}
	if s.rows != 5 || s.invalid != 4 || len(s.subQueue) != 1 {
		t.Fatalf("rows=%d invalid=%d queued=%d", s.rows, s.invalid, len(s.subQueue))
	}
}

func TestImportHistoryBatchSQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`SET search_path TO pg_temp;
	CREATE TEMP TABLE subscriber_imports (id bigserial PRIMARY KEY, user_id int, filename text, format text, status text,
		total int default 0, imported int default 0, invalid int default 0, updated_at timestamptz);
	INSERT INTO subscriber_imports(status) VALUES ('importing');
	CREATE TEMP TABLE processed (email text CHECK (email <> 'error@example.invalid'))`); err != nil {
		t.Fatal(err)
	}
	insert, err := db.Prepare(`INSERT INTO processed SELECT $2::text WHERE $1::uuid IS NOT NULL AND $3::text IS NOT NULL AND ($4::json IS NULL OR true)`)
	if err != nil {
		t.Fatal(err)
	}
	defer insert.Close()
	update, err := db.Prepare(`SELECT $1::int[]`)
	if err != nil {
		t.Fatal(err)
	}
	defer update.Close()
	var notification string
	im := New(Options{BlocklistStmt: insert, UpdateListDateStmt: update, PostCB: func(_ string, data any) error { notification = data.(importStatusTpl).Status; return nil }}, db, importerI18n(t))
	for _, tc := range []struct {
		name, input, status string
		count, invalid      int
	}{
		{"ok", "email\nbad\na@example.invalid\n", StatusFinished, 1, 1},
		{"broken", "email\na@example.invalid\nerror@example.invalid\n", StatusFailed, 0, 0},
		{"stop", "email\na@example.invalid\n", "stopped", 0, 0},
	} {
		s := importerSession(t, im, SessionOpt{UserID: 8, Filename: tc.name, HistoryFormat: "csv", Mode: ModeBlocklist})
		if tc.name == "stop" {
			im.Stop(8)
		}
		if err := s.LoadCSV(importerFile(t, "sample.csv", []byte(tc.input)), ','); err != nil {
			t.Fatal(err)
		}
		s.Start()
		if notification != tc.status || im.GetStats().Status != tc.status {
			t.Errorf("%s: notification=%s status=%s", tc.name, notification, im.GetStats().Status)
		}
		var status string
		var count, invalid int
		if err := db.QueryRow(`SELECT status,imported,invalid FROM subscriber_imports WHERE filename=$1 AND user_id=8`, tc.name).Scan(&status, &count, &invalid); err != nil {
			t.Fatal(err)
		}
		if status != tc.status || count != tc.count || invalid != tc.invalid {
			t.Fatalf("%s: %s %d %d", tc.name, status, count, invalid)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM processed`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("committed=%d err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM subscriber_imports WHERE status='importing' AND user_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("unrelated imports=%d err=%v", n, err)
	}
}
