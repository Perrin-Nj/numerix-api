package content

import (
	"fmt"
	"slices"
	"testing"
)

func rampQ(quest, skill string, grade, diff, n int) *Question {
	q := base()
	q.ID = fmt.Sprintf("cuisine.%s.%03d", quest, n)
	q.Quest, q.Skill, q.Grade, q.Difficulty, q.Status = "cuisine."+quest, skill, grade, diff, StatusPublished
	return q
}

func TestGradeRamp(t *testing.T) {
	env := testEnv()
	mk := func(spec map[int][]int) []*Question {
		var qs []*Question
		n := 0
		for g := 1; g <= 6; g++ {
			for _, d := range spec[g] {
				n++
				qs = append(qs, rampQ("a", "S1", g, d, n))
			}
		}
		return qs
	}
	ok := mk(map[int][]int{3: {1, 2, 3}, 4: {2, 3, 4}, 5: {3, 4, 5}, 6: {4, 5, 5}})
	if is := env.GradeRamp("cuisine", ok, nil); len(is) != 0 {
		t.Fatalf("a rising ramp passes: %v", is)
	}
	// existing data: grades 1 to 4 flat is not judged
	if is := env.GradeRamp("cuisine", mk(map[int][]int{1: {2, 3}, 2: {2, 3}, 3: {2, 3}, 4: {2, 3}}), nil); len(is) != 0 {
		t.Fatalf("grades 1-4 are not judged: %v", is)
	}
	// equal floor is fine when the mean rises
	if is := env.GradeRamp("cuisine", mk(map[int][]int{4: {2, 3, 4}, 5: {2, 4, 5}}), nil); len(is) != 0 {
		t.Fatalf("equal floor, higher mean passes: %v", is)
	}
	// negative: tie in mean
	is := env.GradeRamp("cuisine", mk(map[int][]int{4: {2, 3, 4}, 5: {2, 3, 4}}), nil)
	if !slices.Contains(Codes(is), "ramp_grade") {
		t.Fatalf("tied means must fail: %v", is)
	}
	// negative: inverted
	is = env.GradeRamp("cuisine", mk(map[int][]int{5: {3, 4, 5}, 6: {1, 2, 3}}), nil)
	if !slices.Contains(Codes(is), "ramp_grade") {
		t.Fatalf("inverted must fail: %v", is)
	}
	// negative: floor drops although mean rises
	is = env.GradeRamp("cuisine", mk(map[int][]int{5: {2, 3, 3}, 6: {1, 5, 5}}), nil)
	if !slices.Contains(Codes(is), "ramp_grade") {
		t.Fatalf("falling floor must fail: %v", is)
	}
	// a gap grade is skipped: g4 then g6 is compared directly
	if is := env.GradeRamp("cuisine", mk(map[int][]int{4: {1, 2, 3}, 6: {2, 3, 4}}), nil); len(is) != 0 {
		t.Fatalf("g4<g6 passes: %v", is)
	}
	// draft questions are ignored
	qs := mk(map[int][]int{4: {2, 3, 4}, 5: {3, 4, 5}})
	d := rampQ("a", "S1", 5, 1, 99)
	d.Status = "draft"
	if is := env.GradeRamp("cuisine", append(qs, d), nil); len(is) != 0 {
		t.Fatalf("drafts ignored: %v", is)
	}
}

func TestQuestBandOrder(t *testing.T) {
	env := testEnv()
	quests := []Quest{{ID: "cuisine.a", World: "cuisine", Ord: 1, GradeMin: 5, GradeMax: 5}, {ID: "cuisine.b", World: "cuisine", Ord: 2, GradeMin: 5, GradeMax: 5}}
	qs := []*Question{rampQ("a", "S1", 5, 2, 1), rampQ("a", "S2", 5, 3, 2), rampQ("b", "S3", 5, 4, 3), rampQ("b", "S4", 5, 5, 4)}
	if is := env.GradeRamp("cuisine", qs, quests); len(is) != 0 {
		t.Fatalf("harder second quest passes: %v", is)
	}
	quests[0].Ord, quests[1].Ord = 2, 1 // now quest a (easier) comes after b
	is := env.GradeRamp("cuisine", qs, quests)
	if len(is) != 1 || is[0].Code != "ramp_quest" || is[0].Field != "cuisine.a" {
		t.Fatalf("easier later quest must fail: %v", is)
	}
}
