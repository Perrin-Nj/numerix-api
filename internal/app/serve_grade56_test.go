package app

// Serving for grade 5 and 6 (specs/005-serve-tasks.md): a child is served in the window [effective-1, effective], where
// effective = min(child grade, worlds.grade_max); scene-only worlds never fall back to plain questions.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
)

// g56Clones is how many clones of each question g56World adds per grade (5 and 6) at most.
const g56Clones = 3

// The clones of an approved scene are approved. Every possible clone id is added once, before any test runs, so the
// tests that use clones never write the shared map (they can run in parallel); the ids exist in no other fixture.
func init() {
	for id := range approvedScenes {
		for _, g := range []int{5, 6} {
			for k := 0; k < g56Clones; k++ {
				approvedScenes[g56CloneID(id, g, k)] = true
			}
		}
	}
}

func g56CloneID(id string, grade, k int) string { return fmt.Sprintf("%s.z%d%c", id, grade, 'a'+k) }

// g56World sets worlds.grade_max of a world and, when copies > 0, adds that many published clones of each of its
// questions at grades 5 and 6 (the fixtures do not depend on the unmerged content).
func g56World(t *testing.T, f feedFixture, world string, gmax, copies int) {
	t.Helper()
	f.sql(t, `UPDATE worlds SET grade_max = ? WHERE id = ?`, gmax, world)
	if copies > g56Clones {
		t.Fatalf("copies %d > g56Clones %d", copies, g56Clones)
	}
	if copies > 0 { // one statement for all clones: a row per (question, grade, copy)
		f.sql(t, `INSERT INTO bank_questions (id, world_id, quest_id, skill_id, type, answer_kind, grade, difficulty, status, version, content_json, content_hash, author, source, ai_drafted, reviewed_by, reviewed_at, published_at, retired_at, created_at, updated_at, scene)
			SELECT b.id || '.z' || g.g || char(97 + k.k), b.world_id, b.quest_id, b.skill_id, b.type, b.answer_kind, g.g, b.difficulty, b.status, b.version,
				json_set(b.content_json, '$.id', b.id || '.z' || g.g || char(97 + k.k), '$.grade', g.g), b.content_hash || b.id || '.z' || g.g || char(97 + k.k), b.author, b.source, b.ai_drafted, b.reviewed_by, b.reviewed_at, b.published_at, b.retired_at, b.created_at, b.updated_at, b.scene
			FROM bank_questions b, (SELECT 5 AS g UNION ALL SELECT 6) g, (SELECT 0 AS k UNION ALL SELECT 1 UNION ALL SELECT 2) k
			WHERE b.world_id = ? AND b.status = 'published' AND b.id NOT LIKE '%.z_' AND k.k < ?`, world, copies)
	}
	f.s.cs().bankAt = time.Time{} // the next request re-reads the bank counts and worlds.grade_max
}

type g56Beat struct {
	id        string
	grade     int
	hasScene  bool
	approved  bool
	noContent bool // 409 no_question_available
}

// g56Play plays `chapters` chapters of 5 beats (a new child every 8) and returns every beat with the question it got.
func g56Play(t *testing.T, f feedFixture, grade int, world string, chapters int) (beats []g56Beat, startFail int) {
	t.Helper()
	var k kid
	for c := 0; c < chapters; c++ {
		if c%8 == 0 {
			k = f.newKid(t, grade)
		}
		code, sess, _ := f.gcall(t, "POST", "/v1/children/"+k.id+"/sessions", k.tok, fmt.Sprintf(`{"world":%q,"kind":"chapter"}`, world), nil)
		if code != 201 {
			startFail++
			continue
		}
		sid := sess["id"].(string)
		for i := 0; i < 5; i++ {
			code, beat, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", k.tok, "{}", nil)
			if code != 201 && code != 200 {
				if strings.Contains(raw, "no_question_available") {
					beats = append(beats, g56Beat{noContent: true})
				} else {
					t.Fatalf("beat: %d %s", code, raw)
				}
				break
			}
			beatID := beat["id"].(string)
			p := f.problemOf(t, beatID)
			b := g56Beat{}
			if len(p.Curated) > 0 {
				b.id, _ = p.Metadonnees["bank_id"].(string)
			}
			var sc int
			_ = f.s.Store.R.QueryRow(`SELECT grade, COALESCE(scene,'') <> '' FROM bank_questions WHERE id = ?`, b.id).Scan(&b.grade, &sc)
			b.hasScene, b.approved = sc == 1, approvedScenes[b.id]
			beats = append(beats, b)
			if c, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats/"+beatID+"/answer", k.tok, answerJSON(f.answerFor(t, beatID, i%2 == 0)), map[string]string{"Idempotency-Key": uuid.NewString()}); c != 200 {
				t.Fatalf("answer %d %s", c, raw)
			}
		}
	}
	return beats, startFail
}

func g56Fixture(t *testing.T, scenes bool, world string, gmax, copies int) feedFixture {
	t.Helper()
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = scenes })
	g56World(t, f, world, gmax, copies)
	return f
}

// g56Check asserts every beat of a child of `grade` is a real question inside [lo, hi] (and a scene when sceneOnly).
func g56Check(t *testing.T, name string, beats []g56Beat, lo, hi int, sceneOnly bool) {
	t.Helper()
	if len(beats) < g56Chapters*5*5/6 {
		t.Fatalf("%s: only %d beats of %d", name, len(beats), g56Chapters*5)
	}
	below, inWin := 0, 0
	for _, b := range beats {
		switch {
		case b.noContent, b.id == "":
			t.Fatalf("%s: a beat without a bank question", name)
		case b.grade < lo:
			below++
		case b.grade <= hi:
			inWin++
		}
		if sceneOnly && (!b.hasScene || !b.approved) {
			t.Fatalf("%s: %s has no approved scene", name, b.id)
		}
	}
	if below > 0 || inWin != len(beats) {
		t.Fatalf("%s: %d of %d beats below year %d, %d in [%d,%d]", name, below, len(beats), lo, inWin, lo, hi)
	}
}

// g56Chapters is one child's worth of chapters (a new child every 8): 40 beats per cell keep every copy and grade in play.
const g56Chapters = 8

func TestServeGrade56WindowInGradeMax6World(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("simulation")
	}
	for _, scenes := range []bool{false, true} {
		f := g56Fixture(t, scenes, "espace", 6, 3)
		for _, grade := range []int{5, 6} {
			beats, fail := g56Play(t, f, grade, "espace", g56Chapters)
			if fail > 0 {
				t.Fatalf("scenes=%v grade %d: %d chapters refused", scenes, grade, fail)
			}
			g56Check(t, fmt.Sprintf("scenes=%v grade %d", scenes, grade), beats, grade-1, grade, scenes)
		}
	}
}

// A grade 6 child of a grade 4 world is served as grade 4: years 3 and 4 only, plain or scene-only.
func TestServeGrade6InGradeMax4WorldServesYears3And4(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("simulation")
	}
	for _, scenes := range []bool{false, true} {
		f := g56Fixture(t, scenes, "echecs", 4, 0)
		for _, grade := range []int{5, 6} {
			beats, fail := g56Play(t, f, grade, "echecs", g56Chapters)
			if fail > 0 {
				t.Fatalf("scenes=%v grade %d: %d chapters refused", scenes, grade, fail)
			}
			g56Check(t, fmt.Sprintf("scenes=%v grade %d", scenes, grade), beats, 3, 4, scenes)
		}
	}
}

// A scene-only world with no approved question never serves a plain one: the beat is a 409, the chapter is locked.
func TestSceneOnlyWorldWithoutApprovedNeverServesPlain(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("simulation")
	}
	f := sceneFixture(t, func(p *appconfig.Platform) {
		p.ScenesEnabled = true
		p.ScenesOnlyWorlds = []string{"nature"}
		p.ReadyWorlds = []string{"echecs", "medecine", "espace", "nature"}
		p.DefaultWorlds = []string{"echecs", "medecine", "espace", "nature"}
	})
	for _, grade := range []int{3, 6} {
		beats, _ := g56Play(t, f, grade, "nature", 8)
		for _, b := range beats {
			if !b.noContent {
				t.Fatalf("grade %d: a plain question %s was served in a scene-only world", grade, b.id)
			}
		}
	}
}
