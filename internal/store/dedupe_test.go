package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The dedupe part of migration 0017 keeps an active row first, then the newest, and copies removed rows aside.
func TestMigration0017DedupeKeepsActiveThenNewest(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	body, _ := migrationFiles.ReadFile("migrations/0018_billing_dark.sql")
	part, _, _ := strings.Cut(string(body), "CREATE UNIQUE INDEX")
	for _, q := range []string{
		`DROP INDEX idx_subscriptions_parent_unique`,
		`DROP TABLE subscriptions_dedupe_backup`, // the test DB already ran 0017 with its later columns
		`INSERT INTO parents (id,email,password_hash) VALUES ('p','a@b.c','h')`,
		`INSERT INTO subscriptions (id,parent_id,status,updated_at) VALUES ('old-active','p','active','2026-01-01T00:00:00.000Z'),('new-trial','p','trial','2026-06-01T00:00:00.000Z'),('newest-expired','p','expired','2026-07-01T00:00:00.000Z')`,
	} {
		if _, err := s.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.W.ExecContext(ctx, part); err != nil {
		t.Fatal(err)
	}
	var kept string
	var n int
	_ = s.R.QueryRow(`SELECT id FROM subscriptions WHERE parent_id='p'`).Scan(&kept)
	_ = s.R.QueryRow(`SELECT COUNT(*) FROM subscriptions_dedupe_backup`).Scan(&n)
	if kept != "old-active" || n != 2 {
		t.Fatalf("kept %s, backed up %d", kept, n)
	}
}
