package app

// Quest track (spec 004): unlock, placement, band picker, flag-off equality and a 1000-chapter simulation. The world is
// "cuisine" with four grade 2 quests t1..t4 (bands 1-3, 2-3, 3-4, 4-5) and one grade 3 quest u1, all on the skill of
// cuisine.fournee, each holding 2 clones of the sample question per difficulty 1 to 5.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
	"github.com/Perrin-Nj/numerix-api/internal/content"
	"github.com/Perrin-Nj/numerix-api/internal/seedload"
)

const trackSkill = "ARI-OPE-A02c"

var trackQuests = []struct {
	id         string
	grade, ord int
	band       []int
}{
	{"cuisine.t1", 2, 1, []int{1, 3}}, {"cuisine.t2", 2, 2, []int{2, 3}}, {"cuisine.t3", 2, 3, []int{3, 4}}, {"cuisine.t4", 2, 4, []int{4, 5}},
	{"cuisine.u1", 3, 5, []int{2, 3}},
}

// trackSeed replaces the quests of cuisine by the track quests and fills each with clones of one sample question.
// withTrack=false keeps the same quests and questions without the track fields (the flag-off twin).
func trackSeed(withTrack bool) func(*seedload.Files) {
	return func(files *seedload.Files) {
		var src *content.Question
		for _, q := range files.Questions() {
			if q.ID == "cuisine.fournee.901" {
				src = q
			}
		}
		var base content.Quest
		kept := files.Quests[:0]
		for _, q := range files.Quests {
			if q.ID == "cuisine.fournee" {
				base = q
			}
			if q.World != "cuisine" {
				kept = append(kept, q)
			}
		}
		files.Quests = kept
		var list []*content.Question
		for _, tq := range trackQuests {
			q := base
			q.ID, q.Ord, q.GradeMin, q.GradeMax, q.TargetCount = tq.id, tq.ord, tq.grade, tq.grade, 5
			if withTrack {
				q.Grade, q.Band = tq.grade, tq.band
			}
			files.Quests = append(files.Quests, q)
			n := 800
			for d := 1; d <= 5; d++ {
				for k := 0; k < 2; k++ {
					n++
					c := *src
					c.ID, c.Quest, c.Grade, c.Difficulty, c.Status, c.Style = fmt.Sprintf("%s.%d", tq.id, n), tq.id, tq.grade, d, content.StatusPublished, "context"
					list = append(list, &c)
				}
			}
		}
		files.QuestionFiles = []seedload.QuestionFile{{Name: seedload.ExamplesFile, World: seedload.ExamplesFile, Questions: list}}
	}
}

func trackFixture(t *testing.T, withTrack, flagOn bool) feedFixture {
	t.Helper()
	fastClock(t)
	f := newFeedFixture(t, true)
	seedBank(t, f, trackSeed(withTrack))
	if flagOn {
		f.setPlatform(t, func(p *appconfig.Platform) { p.QuestTrack.Worlds = []string{"cuisine"} })
	}
	return f
}

// setMastery stores a practised skill for the child (a half-life of a million hours: no decay in the test).
func (f feedFixture) setMastery(t *testing.T, childID string, p float64) {
	t.Helper()
	raw := fmt.Sprintf(`{"enfant_id":%q,"etats":{%q:{"p":%v,"demi_vie_h":1000000,"dernier":%q,"nb_revues":3,"nb_obs":10,"pic":%v}}}`,
		childID, trackSkill, p, time.Now().UTC().Format(time.RFC3339Nano), p)
	f.sql(t, `INSERT INTO child_profiles (child_id, bkt) VALUES (?, ?) ON CONFLICT(child_id) DO UPDATE SET bkt = excluded.bkt`, childID, raw)
}

type trackNode struct{ quest, state, reason string }

func (f feedFixture) trackJourney(t *testing.T, k kid) []trackNode {
	t.Helper()
	code, j, raw := f.gcall(t, "GET", "/v1/children/"+k.id+"/journey?world=cuisine", k.tok, "", nil)
	if code != 200 {
		t.Fatalf("journey: %d %s", code, raw)
	}
	var out []trackNode
	for _, n := range j["nodes"].([]any) {
		m := n.(map[string]any)
		tn := trackNode{state: m["state"].(string)}
		if q, ok := m["quest"].(map[string]any); ok {
			tn.quest = q["id"].(string)
		}
		if r, ok := m["locked_reason"].(string); ok {
			tn.reason = r
		}
		out = append(out, tn)
	}
	return out
}

// JourneyNode.grade: the track grade on a track world, the single year of a one-year quest elsewhere, absent for a multi-year quest.
func TestQuestTrackJourneyNodeGrade(t *testing.T) {
	f := trackFixture(t, true, true)
	grades := func(k kid, world string) map[string]any {
		code, j, raw := f.gcall(t, "GET", "/v1/children/"+k.id+"/journey?world="+world, k.tok, "", nil)
		if code != 200 {
			t.Fatalf("journey %s: %d %s", world, code, raw)
		}
		out := map[string]any{}
		for _, n := range j["nodes"].([]any) {
			m := n.(map[string]any)
			id := m["skill_id"].(string)
			if q, ok := m["quest"].(map[string]any); ok {
				id = q["id"].(string)
			}
			out[id] = m["grade"] // nil when absent
		}
		return out
	}
	got := grades(f.newKid(t, 3), "cuisine")
	if got["cuisine.u1"] != float64(3) || got["cuisine.t1"] != float64(2) || got["cuisine.t4"] != float64(2) {
		t.Fatalf("track node grades = %v", got)
	}
	nat := grades(f.newKid(t, 2), "nature") // nature.feuilles serves grades 1 to 2: no single year, no grade
	if g, ok := nat["nature.feuilles"]; ok && g != nil {
		t.Fatalf("a two-year quest must not carry a grade: %v", g)
	}
	if len(nat) == 0 {
		t.Fatal("nature journey is empty: the check above proved nothing")
	}
}

// playChapter starts a chapter (quest "" = the current one) and answers 5 beats, `right` of them correctly.
// It returns the session id and the bank question ids served.
func (f feedFixture) playChapter(t *testing.T, k kid, quest string, right int) (string, []string) {
	t.Helper()
	body := `{"world":"cuisine","kind":"chapter"`
	if quest != "" {
		body += fmt.Sprintf(`,"quest_id":%q`, quest)
	}
	code, sess, raw := f.gcall(t, "POST", "/v1/children/"+k.id+"/sessions", k.tok, body+"}", nil)
	if code != 201 {
		t.Fatalf("start %s: %d %s", quest, code, raw)
	}
	sid := sess["id"].(string)
	var ids []string
	for i := 0; i < 5; i++ {
		code, beat, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", k.tok, "{}", nil)
		if code != 201 && code != 200 {
			t.Fatalf("beat %d: %d %s", i, code, raw)
		}
		beatID := beat["id"].(string)
		ids = append(ids, fmt.Sprint(f.problemOf(t, beatID).Metadonnees["bank_id"]))
		if c, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats/"+beatID+"/answer", k.tok, answerJSON(f.answerFor(t, beatID, i < right)), map[string]string{"Idempotency-Key": uuid.NewString()}); c != 200 {
			t.Fatalf("answer: %d %s", c, raw)
		}
	}
	return sid, ids
}

func (f feedFixture) bankRow(t *testing.T, id string) (quest string, grade, difficulty int) {
	t.Helper()
	if err := f.s.Store.R.QueryRow(`SELECT quest_id, grade, difficulty FROM bank_questions WHERE id = ?`, id).Scan(&quest, &grade, &difficulty); err != nil {
		t.Fatal(err)
	}
	return
}

// US1: q1 open, q2 to q4 locked with previous_quest; finishing q1 with 3 of 5 opens q2; 2 of 5 does not.
func TestQuestTrackUnlockOrder(t *testing.T) {
	f := trackFixture(t, true, true)
	k := f.newKid(t, 2)
	want := []trackNode{{"cuisine.t1", "available", ""}, {"cuisine.t2", "locked", "previous_quest"}, {"cuisine.t3", "locked", "previous_quest"}, {"cuisine.t4", "locked", "previous_quest"}}
	got := f.trackJourney(t, k)
	if fmt.Sprint(got) != fmt.Sprint(want) { // grade 3 quest u1 is not shown to a grade 2 child
		t.Fatalf("new child journey = %v, want %v", got, want)
	}
	code, _, raw := f.gcall(t, "POST", "/v1/children/"+k.id+"/sessions", k.tok, `{"world":"cuisine","kind":"chapter","quest_id":"cuisine.t2"}`, nil)
	if code != 422 || !strings.Contains(raw, "previous_quest") {
		t.Fatalf("locked quest: %d %s", code, raw)
	}
	code, _, raw = f.gcall(t, "POST", "/v1/children/"+k.id+"/sessions", k.tok, `{"world":"cuisine","kind":"chapter","quest_id":"cuisine.u1"}`, nil)
	if code != 422 {
		t.Fatalf("a quest of a later grade must be refused: %d %s", code, raw)
	}
	f.playChapter(t, k, "cuisine.t1", 2) // 2 of 5: not enough
	if got = f.trackJourney(t, k); got[0].state != "in_progress" || got[1].state != "locked" {
		t.Fatalf("after 2 of 5: %v", got)
	}
	f.playChapter(t, k, "", 3) // no quest_id: the current quest, t1 again, 3 of 5
	got = f.trackJourney(t, k)
	if got[0].state != "mastered" || got[1].state != "available" || got[2].state != "locked" {
		t.Fatalf("after 3 of 5: %v", got)
	}
	f.playChapter(t, k, "cuisine.t2", 5)
	if got = f.trackJourney(t, k); got[1].state != "mastered" || got[2].state != "available" || got[3].state != "locked" {
		t.Fatalf("after t2: %v", got)
	}
	// a grade 3 child sees the grade 3 quest first, then the grade 2 quests to replay (never locked)
	k3 := f.newKid(t, 3)
	if got = f.trackJourney(t, k3); got[0].quest != "cuisine.u1" || got[0].state != "available" || got[1].quest != "cuisine.t1" || got[1].state != "available" || len(got) != 5 {
		t.Fatalf("grade 3 journey: %v", got)
	}
}

// US3: a practised strong child skips the quests below its level but q4 needs the placement mastery; a new child never skips.
func TestQuestTrackPlacement(t *testing.T) {
	t.Parallel()
	f := trackFixture(t, true, true)
	strong := f.newKid(t, 2)
	f.setMastery(t, strong.id, 0.8) // target difficulty 1+round(3.2) = 4: t1, t2, t3 (tops 3, 3, 4) are done by level, t4 (top 5) is current
	got := f.trackJourney(t, strong)
	if got[0].state != "mastered" || got[1].state != "mastered" || got[2].state != "mastered" || got[3].state != "available" {
		t.Fatalf("strong child: %v", got)
	}
	code, j, _ := f.gcall(t, "GET", "/v1/children/"+strong.id+"/journey?world=cuisine", strong.tok, "", nil)
	q0 := j["nodes"].([]any)[0].(map[string]any)["quest"].(map[string]any)
	if code != 200 || q0["done_by_level"] != true || q0["grade"] != float64(2) {
		t.Fatalf("done_by_level / grade missing: %v", q0)
	}
	if j["current_skill_id"] != trackSkill {
		t.Fatalf("current skill %v", j["current_skill_id"])
	}
	if _, ids := f.playChapter(t, strong, "", 5); true { // the current quest is t4: only difficulty 4 and 5
		for _, id := range ids {
			if q, _, d := f.bankRow(t, id); q != "cuisine.t4" || d < 4 {
				t.Fatalf("strong child served %s (%s, difficulty %d)", id, q, d)
			}
		}
	}
	medium := f.newKid(t, 2)
	f.setMastery(t, medium.id, 0.2) // target 2: nothing is below the level (t1 top is 3)
	if got = f.trackJourney(t, medium); got[0].state != "available" || got[1].state != "locked" {
		t.Fatalf("medium child: %v", got)
	}
	fresh := f.newKid(t, 2)
	if got = f.trackJourney(t, fresh); got[0].state != "available" {
		t.Fatalf("new child must start at q1: %v", got)
	}
}

// FR-006: a quest session serves only its quest, grade and band, unseen first, then the oldest, never outside the band.
func TestQuestTrackPickerStaysInBand(t *testing.T) {
	f := trackFixture(t, true, true)
	k := f.newKid(t, 2)
	f.sql(t, `UPDATE bank_questions SET grade = 3 WHERE id IN ('cuisine.t1.801', 'cuisine.t1.802')`) // wrong year decoys inside the band
	seen := map[string]int{}
	for c := 0; c < 6; c++ { // t1 holds 6 questions in band (difficulty 1 to 3, two each), minus none: 4 usable after the decoys
		_, ids := f.playChapter(t, k, "cuisine.t1", 0)
		for _, id := range ids {
			q, g, d := f.bankRow(t, id)
			if q != "cuisine.t1" || g != 2 || d < 1 || d > 3 {
				t.Fatalf("served %s: quest %s grade %d difficulty %d", id, q, g, d)
			}
			seen[id]++
		}
		if c == 0 && len(seen) != 4 { // 4 usable questions: all served before the 5th beat re-serves one
			t.Fatalf("first chapter served %d distinct questions, want 4 (unseen first)", len(seen))
		}
	}
	if len(seen) != 4 {
		t.Fatalf("distinct questions served = %d, want the 4 in the band of grade 2: %v", len(seen), seen)
	}
}

// A quest session of a world that is not on the track, or with the flag off, ignores quest_id and plays as before.
func TestQuestTrackFlagOffEqualsToday(t *testing.T) {
	on := trackFixture(t, true, false) // track data in the seed, flag empty
	off := trackFixture(t, false, false)
	a, b := on.newKid(t, 2), off.newKid(t, 2)
	if ja, jb := on.journeyRaw(t, a), off.journeyRaw(t, b); strings.ReplaceAll(ja, a.id, "K") != strings.ReplaceAll(jb, b.id, "K") {
		t.Fatalf("journey differs with the flag off:\n%s\n%s", ja, jb)
	}
	for c := 0; c < 3; c++ {
		sa, ida := on.playChapter(t, a, "cuisine.t3", 3) // quest_id is ignored
		sb, idb := off.playChapter(t, b, "", 3)
		if len(ida) != len(idb) { // the questions of the old path are partly generated at random: only the shape of the result is compared
			t.Fatalf("chapter %d served %v with the data, %v without", c, ida, idb)
		}
		for _, p := range []struct {
			f   feedFixture
			sid string
		}{{on, sa}, {off, sb}} {
			var raw string
			_ = p.f.s.Store.R.QueryRow(`SELECT json FROM sessions WHERE id = ?`, p.sid).Scan(&raw)
			if strings.Contains(raw, "quest_id") {
				t.Fatalf("flag off must not store a quest id: %s", raw)
			}
		}
	}
	// the rollback: clearing the list returns to today's rules
	live := trackFixture(t, true, true)
	k := live.newKid(t, 2)
	if got := live.trackJourney(t, k); got[1].state != "locked" {
		t.Fatalf("flag on: %v", got)
	}
	live.setPlatform(t, func(p *appconfig.Platform) { p.QuestTrack.Worlds = nil })
	if got := live.trackJourney(t, k); got[1].reason == "previous_quest" {
		t.Fatalf("flag cleared but quests still locked by the track: %v", got)
	}
}

func (f feedFixture) journeyRaw(t *testing.T, k kid) string {
	t.Helper()
	code, _, raw := f.gcall(t, "GET", "/v1/children/"+k.id+"/journey?world=cuisine", k.tok, "", nil)
	if code != 200 {
		t.Fatalf("journey: %d %s", code, raw)
	}
	return raw
}

// SC-003: 1000 simulated chapters over the four quests and three levels of mastery serve nothing outside the band,
// the grade or the quest.
func TestQuestTrackSimulationZeroOutOfBand(t *testing.T) {
	t.Parallel()
	f := trackFixture(t, true, true)
	ctx := context.Background()
	kids := map[float64]kid{}
	for _, m := range []float64{0.1, 0.5, 0.9} {
		kids[m] = f.newKid(t, 2)
		f.setMastery(t, kids[m].id, m)
	}
	chapters, served := 0, 0
	for round := 0; chapters < 1000; round++ {
		for _, m := range []float64{0.1, 0.5, 0.9} {
			for _, tq := range trackQuests[:4] {
				sid, last := uuid.NewString(), ""
				for i := 0; i < 5; i++ {
					var id, shape string
					err := f.s.Store.WithWriteTx(ctx, func(tx *sql.Tx) (e error) {
						id, shape, e = f.s.pickInBand(ctx, tx, sid, kids[m].id, "cuisine", tq.id, last)
						return
					})
					if err != nil {
						t.Fatalf("chapter %d beat %d (%s, mastery %v): %v", chapters, i, tq.id, m, err)
					}
					var bank string
					if err := f.s.Store.R.QueryRow(`SELECT bank_id FROM questions WHERE id = ?`, id).Scan(&bank); err != nil {
						t.Fatal(err)
					}
					q, g, d := f.bankRow(t, bank)
					if q != tq.id || g != tq.grade || d < tq.band[0] || d > tq.band[1] {
						t.Fatalf("out of band: %s serves %s (quest %s, grade %d, difficulty %d)", tq.id, bank, q, g, d)
					}
					last = shape
					served++
				}
				chapters++
			}
		}
	}
	t.Logf("%d chapters, %d questions served, 0 outside the band", chapters, served)
}
