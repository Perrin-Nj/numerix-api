package app

import (
	"sync"
	"testing"
)

// Many first requests of a new parent create exactly one subscription row (UNIQUE(parent_id) + INSERT OR IGNORE).
func TestPlLoadSubRaceCreatesOneRow(t *testing.T) {
	f := newFeedFixture(t, true)
	f.sql(t, `INSERT INTO parents (id, email, password_hash) VALUES ('p-2', 'c@d.e', 'x')`)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.s.plLoadSub(t.Context(), "p-2"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var n int
	if err := f.s.Store.R.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE parent_id = 'p-2'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d, %v", n, err)
	}
	if _, err := f.s.Store.W.Exec(`INSERT INTO subscriptions (id, parent_id) VALUES ('dup', 'p-2')`); err == nil {
		t.Fatal("a second row for one parent must be refused")
	}
	for _, tbl := range []string{"payment_events", "migration_backup", "billing_state"} {
		if _, err := f.s.Store.R.Exec(`SELECT 1 FROM ` + tbl + ` LIMIT 1`); err != nil {
			t.Fatalf("%s: %v", tbl, err)
		}
	}
}
