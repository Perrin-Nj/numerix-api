package engine

import "testing"

// Grade 5 and 6, old-rules fallback (no content in the child's own window): never below worlds.grade_max-1, and a
// grade 6 child of a grade 4 world is treated as grade 4. Grades 1 to 4 keep the old fallback to every lower year.
func TestGrade56FallbackNeverBelowWorldMaxMinusOne(t *testing.T) {
	low := BankEntry{World: "echecs", Skill: "GEO-A01", Published: 12, ByGrade: map[int]int{1: 12}}
	ok := BankEntry{World: "echecs", Skill: "GEO-A01", Published: 12, ByGrade: map[int]int{5: 12}}
	for _, c := range []struct {
		name  string
		e     BankEntry
		max   int
		grade int
		want  bool
	}{
		{"g6 world6 only year 1", low, 6, 6, false},
		{"g5 world6 only year 1", low, 6, 5, false},
		{"g6 world6 year 5 in window", ok, 6, 6, true},
		{"g6 world4 only year 1", low, 4, 6, false},
		{"g6 world4 year 5 is above the world", ok, 4, 6, false},
		{"g4 world4 only year 1 keeps the old fallback", low, 4, 4, true},
	} {
		gr := bankWorld(t, true, c.e)
		gr.SetWorldGradeMax(map[string]int{"echecs": c.max})
		if got := gr.PlayableFor("echecs", "GEO-A01", c.grade); got != c.want {
			t.Errorf("%s: PlayableFor = %v, want %v", c.name, got, c.want)
		}
	}
	gr := bankWorld(t, true, BankEntry{World: "echecs", Skill: "GEO-A01", Published: 12, ByGrade: map[int]int{3: 12}})
	gr.SetWorldGradeMax(map[string]int{"echecs": 4})
	if !gr.PlayableFor("echecs", "GEO-A01", 6) || gr.GradeFloor("echecs", 6) != 3 || gr.EffectiveGrade("echecs", 6) != 4 {
		t.Error("grade 6 child of a grade 4 world plays years 3 and 4")
	}
	if gr.GradeFloor("echecs", 4) != 0 || gr.EffectiveGrade("echecs", 4) != 4 {
		t.Error("grades 1 to 4 have no floor")
	}
	off := bankWorld(t, false, BankEntry{World: "echecs", Skill: "GEO-A01", Published: 12, ByGrade: map[int]int{1: 12}})
	off.SetWorldGradeMax(map[string]int{"echecs": 6})
	if off.GradeFloor("echecs", 6) != 0 {
		t.Error("flag off: no floor")
	}
}
