package adminapi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const bulkPath = "/admin/v1/parents/bulk-subscription"

// addParent inserts a parent with a subscription row (status "" = no row) and returns its id.
func addParent(t *testing.T, exec func(string, ...any) error, status, end string, blocked bool) string {
	t.Helper()
	id := uuid.NewString()
	b := "NULL"
	if blocked {
		b = "'2020-01-01T00:00:00.000Z'"
	}
	if err := exec(`INSERT INTO parents (id,email,password_hash,name,locale,blocked_at) VALUES (?,?,'h','N','fr-CA',`+b+`)`, id, id[:8]+"@x.ca"); err != nil {
		t.Fatal(err)
	}
	if status != "" {
		if err := exec(`INSERT INTO subscriptions (id,parent_id,plan_id,status,current_period_end,json) VALUES (?,?,'family_monthly',?,NULLIF(?,''),'{}')`, uuid.NewString(), id, status, end); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

const longAgo = "2020-01-01T00:00:00.000Z"

func bulkEnv(t *testing.T) (call2 func(body string, hdr ...string) (int, map[string]any), exec func(string, ...any) error, view func(id string) map[string]any) {
	h, db := setupDB(t)
	exec = func(q string, a ...any) error { _, err := db.W.Exec(q, a...); return err }
	call2 = func(body string, hdr ...string) (int, map[string]any) {
		c, m, _ := call(h, "POST", bulkPath, body, tok, hdr...)
		return c, m
	}
	view = func(id string) map[string]any {
		_, p, _ := call(h, "GET", "/admin/v1/parents/"+id, "", tok)
		return p["subscription"].(map[string]any)
	}
	return
}

func resultOf(m map[string]any, id string) map[string]any {
	for _, r := range m["results"].([]any) {
		if r.(map[string]any)["parent_id"] == id {
			return r.(map[string]any)
		}
	}
	return nil
}

func body(ids []string, action string, days int, note string) string {
	d := ""
	if days > 0 {
		d = fmt.Sprintf(`,"days":%d`, days)
	}
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = `"` + id + `"`
	}
	return `{"parent_ids":[` + strings.Join(q, ",") + `],"action":"` + action + `"` + d + `,"note":"` + note + `"}`
}

func TestBulkExtend(t *testing.T) {
	call2, exec, view := bulkEnv(t)
	expired := addParent(t, exec, "active", longAgo, false)
	future := time.Now().Add(10 * day).UTC()
	active := addParent(t, exec, "active", future.Format(tsLayout), false)
	none := addParent(t, exec, "", "", false)
	c, m := call2(body([]string{expired, active, none}, "extend", 30, ""), "X-Admin-Actor", "root")
	if c != 200 {
		t.Fatalf("%d %v", c, m)
	}
	got := func(id string) time.Time {
		s := view(id)
		if s["status"] != "active" || s["can_play"] != true {
			t.Fatalf("%s must be active: %v", id, s)
		}
		ts, _ := time.Parse(time.RFC3339, s["renews_at"].(string))
		return ts
	}
	if d := got(expired).Sub(time.Now().Add(30 * day)); d > time.Minute || d < -time.Minute {
		t.Errorf("expired starts from today: %v", d)
	}
	if d := got(active).Sub(future.Add(30 * day)); d > time.Second || d < -time.Second {
		t.Errorf("active extends from its end: %v", d)
	}
	got(none)
	if r := resultOf(m, active); r["status"] != "ok" || r["access_until"] == nil {
		t.Errorf("result: %v", r)
	}
}

func TestBulkFreeAndEndFree(t *testing.T) {
	call2, exec, view := bulkEnv(t)
	p := addParent(t, exec, "active", longAgo, false)
	c, m := call2(body([]string{p}, "free", 0, "founder"))
	if c != 200 || resultOf(m, p)["status"] != "ok" {
		t.Fatalf("free: %d %v", c, m)
	}
	s := view(p)
	fa := s["free_access"].(map[string]any)
	if fa["until"] != nil || fa["reason"] != "founder" || s["can_play"] != true {
		t.Fatalf("open ended grant: %v", s)
	}
	_, m = call2(body([]string{p}, "free", 0, ""))
	if r := resultOf(m, p); r["status"] != "skipped" || r["reason"] != "already_free" {
		t.Fatalf("again: %v", r)
	}
	_, m = call2(body([]string{p}, "end_free", 0, ""))
	if r := resultOf(m, p); r["status"] != "skipped" || r["reason"] != "would_block" { // expired period: ending the grant would block the family
		t.Fatalf("end must not block: %v", r)
	}
	_, m = call2(`{"parent_ids":["` + p + `"],"action":"end_free","force_block":true}`)
	if r := resultOf(m, p); r["status"] != "ok" {
		t.Fatalf("end: %v", r)
	}
	if _, has := view(p)["free_access"]; has {
		t.Fatal("grant must be gone")
	}
	_, m = call2(body([]string{p}, "end_free", 0, ""))
	if r := resultOf(m, p); r["status"] != "skipped" || r["reason"] != "not_free" {
		t.Fatalf("not free: %v", r)
	}
}

func TestBulkMixedBatchDuplicatesAndSkips(t *testing.T) {
	call2, exec, _ := bulkEnv(t)
	ok := addParent(t, exec, "active", longAgo, false)
	blocked := addParent(t, exec, "active", longAgo, true)
	gone := addParent(t, exec, "", "", false)
	if err := exec(`UPDATE parents SET deleted_at=? WHERE id=?`, longAgo, gone); err != nil {
		t.Fatal(err)
	}
	unknown := uuid.NewString()
	c, m := call2(body([]string{ok, unknown, ok, blocked, gone}, "extend", 5, ""))
	if c != 200 {
		t.Fatalf("%d %v", c, m)
	}
	if n := len(m["results"].([]any)); n != 4 {
		t.Fatalf("duplicates run once, want 4 results got %d", n)
	}
	for id, want := range map[string][2]string{ok: {"ok", ""}, unknown: {"failed", "not_found"}, gone: {"failed", "not_found"}, blocked: {"skipped", "blocked"}} {
		r := resultOf(m, id)
		reason, _ := r["reason"].(string)
		if r["status"] != want[0] || reason != want[1] {
			t.Errorf("%s: %v, want %v", id, r, want)
		}
	}
	if cn := m["counts"].(map[string]any); cn["ok"] != 1.0 || cn["failed"] != 2.0 || cn["skipped"] != 1.0 {
		t.Errorf("counts: %v", cn)
	}
}

func TestBulkValidation(t *testing.T) {
	call2, _, _ := bulkEnv(t)
	id := uuid.NewString()
	many := make([]string, 201)
	for i := range many {
		many[i] = uuid.NewString()
	}
	for name, b := range map[string]string{
		"over 200":     body(many, "free", 0, ""),
		"empty":        `{"parent_ids":[],"action":"free"}`,
		"days 0":       `{"parent_ids":["` + id + `"],"action":"extend","days":0}`,
		"days 3651":    body([]string{id}, "extend", 3651, ""),
		"days missing": `{"parent_ids":["` + id + `"],"action":"extend"}`,
		"days on free": body([]string{id}, "free", 5, ""),
		"bad uuid":     `{"parent_ids":["p1"],"action":"free"}`,
		"bad action":   body([]string{id}, "delete", 0, ""),
		"unknown key":  `{"parent_ids":["` + id + `"],"action":"free","x":1}`,
		"long note":    body([]string{id}, "free", 0, strings.Repeat("a", 201)),
	} {
		if c, _ := call2(b); c != 422 {
			t.Errorf("%s: %d, want 422", name, c)
		}
	}
	if c, _ := call2(body(many[:200], "free", 0, "")); c != 200 {
		t.Errorf("exactly 200 is fine: %d", c)
	}
}

func TestBulkAuthAndAudit(t *testing.T) {
	h, db := setupDB(t)
	exec := func(q string, a ...any) error { _, err := db.W.Exec(q, a...); return err }
	p1 := addParent(t, exec, "active", longAgo, false)
	p2 := addParent(t, exec, "", "", false)
	b := body([]string{p1, p2}, "extend", 7, "")
	for _, cred := range []string{"", "nope", "eyJhbGciOiJIUzI1NiJ9.eyJyb2xlIjoicGFyZW50In0.c2ln"} {
		if c, _, _ := call(h, "POST", bulkPath, b, cred); c != 401 && c != 403 {
			t.Errorf("credential %q: %d", cred, c)
		}
	}
	_, a, _ := call(h, "GET", "/admin/v1/audit?page_size=100", "", tok)
	if strings.Contains(toJSON(a), "bulk") {
		t.Fatal("a refused call left an audit row")
	}
	c, m, _ := call(h, "POST", bulkPath, b, tok, "X-Admin-Actor", "root")
	if c != 200 {
		t.Fatal(c, m)
	}
	call(h, "POST", bulkPath, body([]string{p1}, "free", 0, "pilot"), tok, "X-Admin-Actor", "root")
	_, a, _ = call(h, "GET", "/admin/v1/audit?page_size=100", "", tok)
	n := 0
	for _, it := range a["items"].([]any) {
		row := it.(map[string]any)
		d, _ := row["detail"].(string)
		if row["actor"] == "root" && strings.Contains(d, "bulk "+m["bulk_id"].(string)) && strings.Contains(d, "extend 7d") && row["action"] == "parent.bulk_extend" {
			n++
		}
		if row["action"] == "parent.free_access" && !strings.HasPrefix(d, "bulk ") {
			t.Errorf("free audit detail: %q", d)
		}
	}
	if n != 2 {
		t.Fatalf("want 2 extend audit rows, got %d", n)
	}
}

func TestBulkParentsAreIndependent(t *testing.T) {
	call2, exec, view := bulkEnv(t)
	good := addParent(t, exec, "active", longAgo, false)
	bad := addParent(t, exec, "active", longAgo, false)
	// a trigger makes the write of one parent fail
	if err := exec(`CREATE TRIGGER boom BEFORE UPDATE ON subscriptions WHEN NEW.parent_id = '` + bad + `' BEGIN SELECT RAISE(ABORT,'boom'); END`); err != nil {
		t.Fatal(err)
	}
	_, m := call2(body([]string{bad, good}, "extend", 30, ""))
	if r := resultOf(m, bad); r["status"] != "failed" || r["reason"] != "error" {
		t.Fatalf("bad: %v", r)
	}
	if r := resultOf(m, good); r["status"] != "ok" {
		t.Fatalf("good: %v", r)
	}
	if view(good)["status"] != "active" || view(bad)["status"] != "expired" {
		t.Fatal("the failure rolled back or leaked into another parent")
	}
}
