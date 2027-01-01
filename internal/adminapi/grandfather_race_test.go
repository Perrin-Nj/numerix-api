package adminapi

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A payment lands between the candidate list and the write: the parent must stay untouched and no backup row remains.
func TestGrandfatherSkipsParentPaidAfterListing(t *testing.T) {
	_, db := setupDB(t)
	g := gfEnv{t: t, exec: func(q string, a ...any) error { _, err := db.W.Exec(q, a...); return err }}
	id := g.sub("expired", "free", longAgo, "", "{}")
	a := &API{db: db, now: time.Now, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	cands, err := a.grandfatherCandidates(context.Background(), bulkBody{}, false, "b1")
	if err != nil || len(cands) == 0 {
		t.Fatalf("%v %d", err, len(cands))
	}
	if err := g.exec(`UPDATE subscriptions SET status='active', plan_id='family_monthly', provider_ref='sub_9', current_period_end=? WHERE parent_id=?`, time.Now().Add(30*day).UTC().Format(tsLayout), id); err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.ParentID != id {
			continue
		}
		err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
			return a.grandfatherOne(tx, c, "root", "b1", time.Now().Add(14*day), &bulkResult{})
		})
		if _, ok := err.(errSkip); !ok {
			t.Fatalf("want skip, got %v", err)
		}
	}
	var st string
	var n int
	_ = db.R.QueryRow(`SELECT status FROM subscriptions WHERE parent_id=?`, id).Scan(&st)
	_ = db.R.QueryRow(`SELECT COUNT(*) FROM migration_backup WHERE parent_id=?`, id).Scan(&n)
	if st != "active" || n != 0 {
		t.Fatalf("%s %d", st, n)
	}
}

func TestReverseKeepsLaterFreeAccessAndDaysStoredAndCorruptT0(t *testing.T) {
	g := newGF(t)
	id := g.sub("expired", "free", longAgo, "", "{}")
	c, m := g.post(`{"action":"grandfather_trial"}`)
	if c != 200 {
		t.Fatal(c, m)
	}
	if g.str(`SELECT value FROM billing_state WHERE key='grandfather_days'`) != "14" {
		t.Fatal("days not stored beside T0")
	}
	grant := `{"free_access":{"granted_by":"root","granted_at":"x","until":null,"reason":"founder"}}`
	if err := g.exec(`UPDATE subscriptions SET json=? WHERE parent_id=?`, grant, id); err != nil {
		t.Fatal(err)
	}
	if c, m := g.post(`{"action":"reverse_grandfather","bulk_id":"` + m["bulk_id"].(string) + `"}`); c != 200 {
		t.Fatal(c, m)
	}
	if st, _ := g.row(id); st != "expired" || !strings.Contains(g.str(`SELECT json FROM subscriptions WHERE parent_id=?`, id), "founder") {
		t.Fatal("reverse must keep a grant added since")
	}
	if err := g.exec(`UPDATE billing_state SET value='oops' WHERE key='grandfather_t0'`); err != nil {
		t.Fatal(err)
	}
	if c, _ := g.post(`{"action":"grandfather_trial"}`); c != 500 {
		t.Fatalf("corrupt T0 = %d", c)
	}
}
