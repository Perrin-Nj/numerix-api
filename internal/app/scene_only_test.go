package app

// Scene-only worlds: with platform.scenes_enabled on, a listed world serves only approved scene questions.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
	"github.com/Perrin-Nj/numerix-api/internal/content"
)

type sceneRun struct {
	beats, noQuestion, startFail, plain int
	ids                                 map[string]bool
	problems                            []string
}

// playScenes plays chapters of 5 beats in world until `want` beats were served (new child every 8 chapters).
func playScenes(t *testing.T, f feedFixture, grade int, world string, want int) *sceneRun {
	t.Helper()
	r := &sceneRun{ids: map[string]bool{}}
	var k kid
	for c := 0; r.beats < want && c < 200; c++ {
		if c%8 == 0 {
			k = f.newKid(t, grade)
		}
		code, sess, raw := f.gcall(t, "POST", "/v1/children/"+k.id+"/sessions", k.tok, fmt.Sprintf(`{"world":%q,"kind":"chapter"}`, world), nil)
		if code != 201 {
			r.startFail++
			r.problems = append(r.problems, fmt.Sprintf("g%d start %d %s", grade, code, raw))
			return r
		}
		sid := sess["id"].(string)
		for i := 0; i < 5; i++ {
			code, beat, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats", k.tok, "{}", nil)
			if code != 201 && code != 200 {
				if strings.Contains(raw, "no_question_available") {
					r.noQuestion++
				}
				r.problems = append(r.problems, fmt.Sprintf("g%d beat %d: %d %s", grade, i, code, raw))
				return r
			}
			beatID := beat["id"].(string)
			r.beats++
			p := f.problemOf(t, beatID)
			var id string
			if len(p.Curated) > 0 {
				id = p.Metadonnees["bank_id"].(string)
			}
			r.ids[id] = true
			if !approvedScenes[id] {
				r.plain++
			}
			var withScene int
			_ = f.s.Store.R.QueryRow(`SELECT COUNT(*) FROM bank_questions WHERE id = ? AND COALESCE(scene,'') <> ''`, id).Scan(&withScene)
			if withScene == 0 {
				r.plain++
			}
			if c, _, raw := f.gcall(t, "POST", "/v1/sessions/"+sid+"/beats/"+beatID+"/answer", k.tok, answerJSON(f.answerFor(t, beatID, i%2 == 0)), map[string]string{"Idempotency-Key": uuid.NewString()}); c != 200 {
				r.problems = append(r.problems, fmt.Sprintf("answer %d %s", c, raw))
				return r
			}
		}
	}
	return r
}

func sceneFixture(t *testing.T, mutate func(*appconfig.Platform)) feedFixture {
	t.Helper()
	fastClock(t)
	f := newFeedFixture(t, true)
	f.setPlatform(t, func(p *appconfig.Platform) { p.GradeWindow = true; mutate(p) })
	seedFull(t, f)
	return f
}

func TestSceneOnlyWorldServesOnlyApprovedWithoutDeadEnds(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = true })
	if len(approvedScenes) == 0 {
		t.Fatal("no approved scene ids")
	}
	for _, world := range []string{"espace", "echecs", "medecine"} {
		for grade := 1; grade <= 4; grade++ {
			r := playScenes(t, f, grade, world, 60)
			if r.noQuestion+r.startFail > 0 || len(r.problems) > 0 || r.beats < 60 {
				t.Fatalf("%s grade %d: %d beats, no_question=%d start=%d %v", world, grade, r.beats, r.noQuestion, r.startFail, r.problems)
			}
			if r.plain > 0 {
				t.Fatalf("%s grade %d: %d beats without an approved scene", world, grade, r.plain)
			}
			t.Logf("%s grade %d: %d beats, %d distinct approved questions", world, grade, r.beats, len(r.ids))
		}
	}
}

func TestSceneOnlyOffOrNotListedIsUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	for _, c := range []struct {
		name string
		mut  func(*appconfig.Platform)
	}{
		{"flag off", func(p *appconfig.Platform) { p.ScenesEnabled = false }},
		{"world not listed", func(p *appconfig.Platform) { p.ScenesEnabled = true; p.ScenesOnlyWorlds = []string{"medecine"} }},
		{"world not listed (echecs and espace out)", func(p *appconfig.Platform) { p.ScenesEnabled = true; p.ScenesOnlyWorlds = []string{"nature"} }},
		{"empty list", func(p *appconfig.Platform) { p.ScenesEnabled = true; p.ScenesOnlyWorlds = []string{} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := sceneFixture(t, c.mut)
			for _, world := range []string{"espace", "echecs"} {
				r := playScenes(t, f, 3, world, 100)
				if r.plain == 0 {
					t.Fatalf("%s served only scene questions (%d beats): the rule must not apply", world, r.beats)
				}
			}
		})
	}
}

// A listed world with no approved question keeps playing as before (a world outside the three released ones has none).
func TestSceneOnlyListedWorldWithoutApprovedPlaysAsBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	f := sceneFixture(t, func(p *appconfig.Platform) {
		p.ScenesEnabled = true
		p.ScenesOnlyWorlds = []string{"nature"}
		p.ReadyWorlds = []string{"echecs", "medecine", "espace", "nature"}
		p.DefaultWorlds = []string{"echecs", "medecine", "espace", "nature"}
	})
	for grade := 1; grade <= 4; grade++ {
		r := playScenes(t, f, grade, "nature", 40)
		if r.beats < 40 || len(r.problems) > 0 {
			t.Fatalf("nature grade %d: %d beats %v", grade, r.beats, r.problems)
		}
		if r.plain == 0 {
			t.Fatalf("nature grade %d served only scene questions: it has no approved scene, the rule must not apply", grade)
		}
	}
	for id := range approvedScenes {
		if strings.HasPrefix(id, "nature.") {
			t.Fatalf("nature id %s is approved", id)
		}
	}
}

// The approved medecine pool per grade (the 18 shipped 3D scenes): 8, 9, none at grade 3 and 1.
func TestApprovedMedecinePoolPerGrade(t *testing.T) {
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = true })
	rows, err := f.s.Store.R.QueryContext(context.Background(), `SELECT id, grade FROM bank_questions WHERE world_id = 'medecine' AND status = 'published' AND COALESCE(scene,'') <> ''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	per := map[int]int{}
	for rows.Next() {
		var id string
		var g int
		_ = rows.Scan(&id, &g)
		if approvedScenes[id] {
			per[g]++
		}
	}
	if want := map[int]int{1: 8, 2: 9, 4: 1}; fmt.Sprint(per) != fmt.Sprint(want) {
		t.Fatalf("approved medecine scene questions per grade = %v, want %v", per, want)
	}
}

// The approved chess pool per grade (the 44 reviewed 3D scenes): 14, 11, 12 and 7.
func TestApprovedEchecsPoolPerGrade(t *testing.T) {
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = true })
	rows, err := f.s.Store.R.QueryContext(context.Background(), `SELECT id, grade FROM bank_questions WHERE world_id = 'echecs' AND status = 'published' AND COALESCE(scene,'') <> ''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	per := map[int]int{}
	for rows.Next() {
		var id string
		var g int
		_ = rows.Scan(&id, &g)
		if approvedScenes[id] {
			per[g]++
		}
	}
	if want := map[int]int{1: 14, 2: 11, 3: 12, 4: 7}; fmt.Sprint(per) != fmt.Sprint(want) {
		t.Fatalf("approved echecs scene questions per grade = %v, want %v", per, want)
	}
}

func TestApprovedPoolPerGrade(t *testing.T) {
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = true })
	rows, err := f.s.Store.R.QueryContext(context.Background(), `SELECT id, grade FROM bank_questions WHERE world_id = 'espace' AND status = 'published' AND COALESCE(scene,'') <> ''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	per := map[int]int{}
	for rows.Next() {
		var id string
		var g int
		_ = rows.Scan(&id, &g)
		if approvedScenes[id] {
			per[g]++
		}
	}
	t.Logf("approved espace scene questions per grade: %v", per)
	var _ content.Question
	if per[1] == 0 || per[2] == 0 || per[3] == 0 || per[4] == 0 {
		t.Fatalf("a grade has no approved scene question: %v", per)
	}
}

// Fail closed: a grade 5 or 6 child of a scene-only world is served approved scene questions of the world's highest
// year (4 today), never a crash, never a plain question, never a year above the bank.
func TestSceneOnlyAboveGrade4ServesTopYear(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	f := sceneFixture(t, func(p *appconfig.Platform) { p.ScenesEnabled = true })
	for _, world := range []string{"espace", "echecs", "medecine"} {
		for _, grade := range []int{5, 6} {
			r := playScenes(t, f, grade, world, 30)
			if r.noQuestion+r.startFail > 0 || len(r.problems) > 0 || r.beats < 30 || r.plain > 0 {
				t.Fatalf("%s grade %d: %d beats, plain=%d %v", world, grade, r.beats, r.plain, r.problems)
			}
			for id := range r.ids {
				var g int
				_ = f.s.Store.R.QueryRow(`SELECT grade FROM bank_questions WHERE id = ?`, id).Scan(&g)
				if g > 4 {
					t.Fatalf("%s grade %d child got a grade %d question", world, grade, g)
				}
			}
		}
	}
}
