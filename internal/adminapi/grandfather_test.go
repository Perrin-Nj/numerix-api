package adminapi

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type gfEnv struct {
	t    *testing.T
	post func(string) (int, map[string]any)
	exec func(string, ...any) error
	str  func(q string, a ...any) string
}

func newGF(t *testing.T) gfEnv {
	h, db := setupDB(t)
	return gfEnv{t: t,
		post: func(b string) (int, map[string]any) {
			c, m, _ := call(h, "POST", bulkPath, b, tok, "X-Admin-Actor", "root")
			return c, m
		},
		exec: func(q string, a ...any) error { _, err := db.W.Exec(q, a...); return err },
		str: func(q string, a ...any) string {
			var v string
			if err := db.R.QueryRow(q, a...).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}}
}

// sub adds a parent with a full subscription row.
func (g gfEnv) sub(status, plan, trialEnd, ref, extra string) string {
	id := uuid.NewString()
	if err := g.exec(`INSERT INTO parents (id,email,password_hash,name,locale) VALUES (?,?,'h','N','fr-CA')`, id, id[:8]+"@example.ca"); err != nil {
		g.t.Fatal(err)
	}
	if err := g.exec(`INSERT INTO subscriptions (id,parent_id,plan_id,status,trial_ends_at,provider_ref,json) VALUES (?,?,?,?,NULLIF(?,''),NULLIF(?,''),?)`,
		uuid.NewString(), id, plan, status, trialEnd, ref, extra); err != nil {
		g.t.Fatal(err)
	}
	return id
}

func (g gfEnv) row(id string) (status, end string) {
	return g.str(`SELECT status FROM subscriptions WHERE parent_id=?`, id), g.str(`SELECT COALESCE(trial_ends_at,'') FROM subscriptions WHERE parent_id=?`, id)
}

func TestGrandfatherScopeDryRunIdempotentReverse(t *testing.T) {
	g := newGF(t)
	soon := time.Now().Add(2 * day).UTC().Format(tsLayout)
	far := time.Now().Add(60 * day).UTC().Format(tsLayout)
	exp := g.sub("expired", "free", longAgo, "", "{}")
	unp := g.sub("unpaid", "free", "", "", "{}")
	tr := g.sub("trial", "free", soon, "", "{}")
	long := g.sub("trial", "free", far, "", "{}")
	paid := g.sub("active", "family_monthly", "", "sub_1", "{}")
	canc := g.sub("canceled", "family_monthly", "", "sub_2", "{}")
	withRef := g.sub("expired", "free", longAgo, "sub_3", "{}")

	// dry run: preview only, no T0, no change, masked emails
	c, m := g.post(`{"action":"grandfather_trial","dry_run":true}`)
	if c != 200 || m["dry_run"] != true {
		t.Fatalf("dry: %d %v", c, m)
	}
	if st, _ := g.row(exp); st != "expired" {
		t.Fatal("dry run changed data")
	}
	if n := g.str(`SELECT COUNT(*) FROM billing_state`); n != "0" {
		t.Fatal("dry run stored T0")
	}
	if r := resultOf(m, exp); r == nil || r["status"] != "ok" || !strings.Contains(r["email"].(string), "***@") || r["new_trial_end"] == nil {
		t.Fatalf("preview row: %v", r)
	}
	for _, id := range []string{paid, canc, withRef} {
		if resultOf(m, id) != nil {
			t.Fatalf("%s must be out of scope", id)
		}
	}

	// real run
	c, m = g.post(`{"action":"grandfather_trial"}`)
	if c != 200 {
		t.Fatalf("run: %d %v", c, m)
	}
	bulk := m["bulk_id"].(string)
	target := m["trial_ends_at"].(string)
	for _, id := range []string{exp, unp, tr} {
		if st, end := g.row(id); st != "trial" || end != target {
			t.Fatalf("%s: %s %s want trial %s", id, st, end, target)
		}
	}
	if _, end := g.row(long); end != far { // never shortened
		t.Fatalf("long trial shortened: %s", end)
	}
	if st, _ := g.row(paid); st != "active" {
		t.Fatal("active touched")
	}
	if st, _ := g.row(canc); st != "canceled" {
		t.Fatal("canceled touched")
	}
	if st, _ := g.row(withRef); st != "expired" {
		t.Fatal("provider ref touched")
	}
	if n := g.str(`SELECT COUNT(*) FROM migration_backup WHERE bulk_id=?`, bulk); n != "3" {
		t.Fatalf("backup rows %s", n)
	}
	if n := g.str(`SELECT COUNT(*) FROM admin_audit WHERE action='parent.grandfather_trial' AND detail LIKE ?`, "bulk "+bulk+"%"); n != "3" {
		t.Fatalf("audit rows %s", n)
	}

	// re-run: same T0, nothing to do
	c, m = g.post(`{"action":"grandfather_trial"}`)
	if c != 200 || m["trial_ends_at"] != target || m["counts"].(map[string]any)["ok"] != float64(0) {
		t.Fatalf("rerun must be a no-op: %d %v", c, m["counts"])
	}

	// a parent that changed since is left alone on reverse; the others are restored
	if err := g.exec(`UPDATE subscriptions SET trial_ends_at=? WHERE parent_id=?`, far, unp); err != nil {
		t.Fatal(err)
	}
	c, m = g.post(`{"action":"reverse_grandfather","bulk_id":"` + bulk + `"}`)
	if c != 200 {
		t.Fatalf("reverse: %d %v", c, m)
	}
	if st, end := g.row(exp); st != "expired" || end != longAgo {
		t.Fatalf("exp not restored: %s %s", st, end)
	}
	if st, end := g.row(tr); st != "trial" || end != soon {
		t.Fatalf("trial not restored: %s %s", st, end)
	}
	if r := resultOf(m, unp); r["reason"] != "changed_since" {
		t.Fatalf("changed parent: %v", r)
	}
}

func TestGrandfatherWindowClosed(t *testing.T) {
	g := newGF(t)
	old := time.Now().Add(-20 * day).UTC().Format(time.RFC3339)
	if err := g.exec(`INSERT INTO billing_state (key,value) VALUES ('grandfather_t0',?)`, old); err != nil {
		t.Fatal(err)
	}
	if c, m := g.post(`{"action":"grandfather_trial"}`); c != 409 {
		t.Fatalf("closed window: %d %v", c, m)
	}
}

func TestEndFreeAfterGrandfatherAndKeepReasons(t *testing.T) {
	g := newGF(t)
	free := `{"free_access":{"granted_by":"root","granted_at":"2026-01-01T00:00:00.000Z","until":null,"reason":"pilot"}}`
	a := g.sub("expired", "free", longAgo, "", free)
	b := g.sub("expired", "free", longAgo, "", strings.Replace(free, "pilot", "founder", 1))
	end := func(id string, extra string) map[string]any {
		_, m := g.post(`{"parent_ids":["` + id + `"],"action":"end_free"` + extra + `}`)
		return resultOf(m, id)
	}
	if r := end(a, ""); r["reason"] != "would_block" {
		t.Fatalf("end before grandfather must not block: %v", r)
	}
	if c, _ := g.post(`{"action":"grandfather_trial"}`); c != 200 {
		t.Fatal("grandfather")
	}
	if r := end(b, `,"keep_reasons":["founder"]`); r["reason"] != "kept_by_reason" {
		t.Fatalf("whitelist: %v", r)
	}
	if r := end(a, `,"dry_run":true`); r["status"] != "ok" || !strings.Contains(g.str(`SELECT json FROM subscriptions WHERE parent_id=?`, a), "free_access") {
		t.Fatalf("dry run: %v", r)
	}
	if r := end(a, ""); r["status"] != "ok" {
		t.Fatalf("grandfathered parent can end: %v", r)
	}
	if st, _ := g.row(a); st != "trial" {
		t.Fatal("parent must still have access")
	}
}
