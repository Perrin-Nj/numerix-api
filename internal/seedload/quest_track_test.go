package seedload

import (
	"fmt"
	"testing"

	"github.com/Perrin-Nj/numerix-api/internal/content"
)

var trackBands = map[int][][2]int{
	1: {{1, 2}, {2, 3}, {3, 4}, {4, 5}}, 2: {{1, 3}, {2, 3}, {3, 4}, {4, 5}},
	3: {{2, 3}, {2, 4}, {3, 4}, {4, 5}}, 4: {{2, 4}, {3, 4}, {3, 5}, {4, 5}},
}

// trackFiles is a complete valid track world "w": 16 quests, 5 published questions inside each band, all approved.
func trackFiles() *Files {
	f := &Files{Approved: map[string]bool{}}
	var qs []*content.Question
	for g := 1; g <= 4; g++ {
		for ord := 1; ord <= 4; ord++ {
			b := trackBands[g][ord-1]
			id := fmt.Sprintf("w.g%dq%d", g, ord)
			f.Quests = append(f.Quests, content.Quest{ID: id, World: "w", Ord: ord, Grade: g, Band: []int{b[0], b[1]}})
			for i := 0; i < 5; i++ {
				q := &content.Question{ID: fmt.Sprintf("%s.%03d", id, i+1), Quest: id, Grade: g, Difficulty: b[0] + i%(b[1]-b[0]+1), Status: content.StatusPublished}
				f.Approved[q.ID] = true
				qs = append(qs, q)
			}
		}
	}
	f.QuestionFiles = []QuestionFile{{Name: "w", World: "w", Questions: qs}}
	return f
}

func codes(issues []content.Issue) map[string]content.Issue {
	out := map[string]content.Issue{}
	for _, is := range issues {
		out[is.Code] = is
	}
	return out
}

func TestQuestTrackValidWorldHasNoIssue(t *testing.T) {
	f := trackFiles()
	f.QuestTrackWorlds = []string{"w"}
	if is := f.validateQuestTrack(); len(is) != 0 {
		t.Fatalf("valid track raised %v", is)
	}
}

// Without track data and without being listed a world raises nothing: today's seed is unchanged.
func TestQuestTrackUntouchedWorldRaisesNothing(t *testing.T) {
	f := trackFiles()
	for i := range f.Quests {
		f.Quests[i].Grade, f.Quests[i].Band = 0, nil
	}
	if is := f.validateQuestTrack(); len(is) != 0 {
		t.Fatalf("untouched world raised %v", is)
	}
}

func TestQuestTrackRules(t *testing.T) {
	quest := func(f *Files, id string) *content.Quest {
		for i := range f.Quests {
			if f.Quests[i].ID == id {
				return &f.Quests[i]
			}
		}
		t.Fatalf("no quest %s", id)
		return nil
	}
	cases := []struct {
		code   string
		mutate func(f *Files)
		hard   bool // an error even when the check is the soft one of its code
	}{
		{"quest_track_ord", func(f *Files) { quest(f, "w.g2q3").Ord = 5 }, true},
		{"quest_track_ord", func(f *Files) { quest(f, "w.g1q1").Band = nil }, true},
		{"quest_band_order", func(f *Files) { quest(f, "w.g3q2").Band = []int{2, 3} }, true}, // mean does not rise
		{"quest_band_order", func(f *Files) { quest(f, "w.g1q2").Band = []int{1, 5} }, true}, // hi rises but q3 would drop below
		{"quest_grade_start", func(f *Files) { *quest(f, "w.g2q1") = withBand(*quest(f, "w.g2q1"), 4, 5) }, true},
		{"quest_requires", func(f *Files) { quest(f, "w.g1q2").Requires = "w.g1q4" }, true},
		{"quest_requires", func(f *Files) { quest(f, "w.g1q2").Requires = "nope.q" }, true},
		{"quest_min_bank", func(f *Files) { f.QuestionFiles[0].Questions[0].Status = content.StatusDraft }, true},
		{"question_band", func(f *Files) { f.QuestionFiles[0].Questions[0].Difficulty = 5 }, true},
		{"question_band", func(f *Files) { f.QuestionFiles[0].Questions[1].Grade = 3 }, true},
		{"grade_floor", func(f *Files) {
			for _, q := range f.QuestionFiles[0].Questions[:20] { // all of grade 1 but 4 questions
				q.Status = content.StatusDraft
			}
			f.QuestionFiles[0].Questions[0].Status = content.StatusPublished
		}, true},
		{"world_min_approved", func(f *Files) { f.Approved = map[string]bool{"w.g1q1.001": true} }, true},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%02d_%s", i, c.code), func(t *testing.T) {
			f := trackFiles()
			c.mutate(f)
			f.QuestTrackWorlds = nil
			if is, ok := codes(f.validateQuestTrack())[c.code]; !ok || !is.Warning {
				t.Fatalf("world not enabled: want warning %s, got %v", c.code, f.validateQuestTrack())
			}
			f.QuestTrackWorlds = []string{"w"}
			if is, ok := codes(f.validateQuestTrack())[c.code]; !ok || is.Warning {
				t.Fatalf("world enabled: want error %s, got %v", c.code, f.validateQuestTrack())
			}
		})
	}
}

// An enabled world with no track data at all is refused; a soft grade_floor (below 20) stays a warning.
func TestQuestTrackEnabledWithoutDataAndSoftFloor(t *testing.T) {
	f := &Files{QuestTrackWorlds: []string{"w"}}
	if is := codes(f.validateQuestTrack()); is["quest_track_ord"].Warning || is["world_min_approved"].Warning {
		t.Fatalf("empty enabled world must fail: %v", is)
	}
	g := trackFiles()
	g.QuestTrackWorlds = []string{"w"}
	g.QuestionFiles[0].Questions = g.QuestionFiles[0].Questions[:78] // grade 4 keeps 18 published: below 20, above 8
	is := codes(g.validateQuestTrack())
	if gf, ok := is["grade_floor"]; !ok || !gf.Warning {
		t.Fatalf("grade 4 at 18 questions: want a grade_floor warning, got %v", is)
	}
}

func withBand(q content.Quest, lo, hi int) content.Quest { q.Band = []int{lo, hi}; return q }

// Grades 5 and 6 are optional; once a world has one it follows the same rules as grades 1 to 4.
func TestQuestTrackGrades5And6(t *testing.T) {
	f := trackFiles()
	f.QuestTrackWorlds = []string{"w"}
	bands := [][2]int{{3, 4}, {3, 5}, {4, 5}, {5, 5}}
	var qs []*content.Question
	for ord := 1; ord <= 4; ord++ {
		b := bands[ord-1]
		id := fmt.Sprintf("w.g5q%d", ord)
		f.Quests = append(f.Quests, content.Quest{ID: id, World: "w", Ord: ord, Grade: 5, Band: []int{b[0], b[1]}})
		for i := 0; i < 5; i++ {
			q := &content.Question{ID: fmt.Sprintf("%s.%03d", id, i+1), Quest: id, Grade: 5, Difficulty: b[0] + i%(b[1]-b[0]+1), Status: content.StatusPublished}
			f.Approved[q.ID] = true
			qs = append(qs, q)
		}
	}
	f.QuestionFiles[0].Questions = append(f.QuestionFiles[0].Questions, qs...)
	if is := f.validateQuestTrack(); len(is) != 0 {
		t.Fatalf("valid grade 5 raised %v", is)
	}
	f.Quests = f.Quests[:len(f.Quests)-1] // grade 5 with three quests: refused
	if is := codes(f.validateQuestTrack()); is["quest_track_ord"].Warning || is["quest_track_ord"].Code == "" {
		t.Fatalf("a grade 5 with three quests must fail: %v", is)
	}
	f.Quests = append(f.Quests, content.Quest{ID: "w.g7q1", World: "w", Ord: 1, Grade: 7, Band: []int{1, 2}})
	if is := codes(f.validateQuestTrack()); is["quest_track_ord"].Warning {
		t.Fatalf("grade 7 must fail: %v", is)
	}
}
