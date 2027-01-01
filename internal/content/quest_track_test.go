package content

import (
	"strings"
	"testing"
)

// A quest without track data hashes exactly as before spec 004, so an existing database sees no change on the next seed run.
func TestQuestWithoutTrackKeepsItsHash(t *testing.T) {
	q := Quest{ID: "w.q", World: "w", Ord: 1, Skill: "S", GradeMin: 1, GradeMax: 2, TargetCount: 5}
	raw, err := Canonical(q)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "grade\"") || strings.Contains(string(raw), "band") || strings.Contains(string(raw), "requires") {
		t.Fatalf("track fields leak into the canonical quest: %s", raw)
	}
	q.Grade, q.Band = 2, []int{1, 3}
	if !q.InTrack() {
		t.Fatal("a quest with grade and band is on the track")
	}
}
