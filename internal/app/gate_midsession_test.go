package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The clock of the billing rules is the injected one: gate, public view and the admin view share access.Effective.
func TestExpireMidSessionOpenChapterFinishesNextSessionBlocked(t *testing.T) {
	f := newFeedFixture(t, true)
	base := time.Now().UTC()
	f.sql(t, `INSERT INTO subscriptions (id, parent_id, plan_id, status, trial_ends_at) VALUES ('s1','p-1','free','trial',?)`,
		base.Add(time.Hour).Format(plTSLayout))
	sid := f.startChapter(t, "")
	code, beat, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", f.childTok, "{}", nil)
	if code != 201 {
		t.Fatalf("first beat: %d %s", code, raw)
	}
	// time passes: the trial ends while the beat is open (injected clock, no SQL edit)
	f.s.game().now = func() time.Time { return base.Add(2 * time.Hour) }
	if code, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", f.childTok, "{}", nil); code != 200 {
		t.Fatalf("open beat must come back while expired: %d %s", code, raw)
	}
	b, _ := json.Marshal(map[string]any{"answer": "x"})
	if code, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats/"+beat["id"].(string)+"/answer", f.childTok, string(b),
		map[string]string{"Idempotency-Key": uuid.NewString()}); code == 402 {
		t.Fatalf("answer is never gated: %d %s", code, raw)
	}
	if code, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", f.childTok, "{}", nil); code == 402 {
		t.Fatalf("a chapter already running finishes: %d %s", code, raw)
	}
	if code, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/finish", f.childTok, "{}", nil); code == 402 {
		t.Fatalf("finish is never gated: %d %s", code, raw)
	}
	code, out, _ := f.gcall(t, "POST", "/v1/children/"+f.childID+"/sessions", f.childTok, `{"world":"nature","kind":"chapter"}`, nil)
	if code != 402 || out["code"] != "subscription_inactive" {
		t.Fatalf("next session must be 402: %d %v", code, out)
	}
	if code, out, _ := f.subscription(t, f.parentTok); code != 200 || out["can_play"] != false {
		t.Fatalf("public view uses the same clock: %d %v", code, out)
	}
}

func TestStartSessionStillGated(t *testing.T) {
	f := newFeedFixture(t, true)
	f.sql(t, `INSERT INTO subscriptions (id, parent_id, plan_id, status, trial_ends_at) VALUES ('s1','p-1','free','trial',?)`,
		time.Now().Add(-time.Hour).UTC().Format(plTSLayout))
	if code, _, _ := f.gcall(t, "POST", "/v1/children/"+f.childID+"/sessions", f.childTok, `{"world":"nature","kind":"chapter"}`, nil); code != 402 {
		t.Fatalf("expired start = %d", code)
	}
}
