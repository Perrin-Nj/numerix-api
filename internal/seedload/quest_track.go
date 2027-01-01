package seedload

// Quest track rules (spec 004 FR-008). A world takes part when one of its quests carries track data or when it is listed
// in Files.QuestTrackWorlds (platform.quest_track.worlds). A listed world gets ERRORS (it would break children), any
// other world only WARNINGS (content still being written), and a world without track data raises nothing, so the seed of
// today validates exactly as before.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Perrin-Nj/numerix-api/internal/content"
	"github.com/Perrin-Nj/numerix-api/seed"
)

// Floors of the track, from the owner decisions of spec 004.
const (
	trackCoreGrades    = 4  // grades 1 to 4 are required on an enabled track
	trackMaxGrade      = 6  // grades 5 and 6 are optional (B1 grade cap)
	trackMinBank       = 5  // published questions inside the band of one quest
	trackGradeHard     = 8  // published questions per grade of a world (error below)
	trackGradeSoft     = 20 // published questions per grade of a world (warning below)
	trackWorldApproved = 50 // approved 3D questions per world (hard floor)
)

func mean(b []int) float64 { return float64(b[0]+b[1]) / 2 }

// validateQuestTrack returns the issues of the track rules for every taking-part world.
func (f *Files) validateQuestTrack() []content.Issue {
	var out []content.Issue
	byWorld := map[string][]content.Quest{}
	for _, q := range f.Quests {
		if q.Grade != 0 || len(q.Band) != 0 || q.Requires != "" {
			byWorld[q.World] = append(byWorld[q.World], q)
		}
	}
	for _, w := range f.QuestTrackWorlds {
		if _, ok := byWorld[w]; !ok {
			byWorld[w] = nil
		}
	}
	approved := f.Approved
	if approved == nil {
		approved = seed.SceneApproved()
	}
	worlds := make([]string, 0, len(byWorld))
	for w := range byWorld {
		worlds = append(worlds, w)
	}
	slices.Sort(worlds)
	for _, w := range worlds {
		on := slices.Contains(f.QuestTrackWorlds, w)
		add := func(code, id, msg string, hard bool) {
			out = append(out, content.Issue{Code: code, Field: id, Message: msg, Warning: !(on && hard)})
		}
		quests := byWorld[w]
		byID := map[string]content.Quest{}
		for _, q := range quests {
			byID[q.ID] = q
		}
		// quest_track_ord: four quests per grade 1..4 with contiguous ord 1..4, and complete track data
		perGrade := map[int][]content.Quest{}
		for _, q := range quests {
			if q.Grade < 1 || q.Grade > trackMaxGrade || len(q.Band) != 2 {
				add("quest_track_ord", q.ID, "a track quest needs grade 1..6 and band [lo,hi]", true)
				continue
			}
			perGrade[q.Grade] = append(perGrade[q.Grade], q)
		}
		for g := 1; g <= trackMaxGrade; g++ {
			list := perGrade[g]
			if g > trackCoreGrades && len(list) == 0 {
				continue // grades 5 and 6 are optional; once a world has one, it needs its four quests like any other
			}
			slices.SortFunc(list, func(a, b content.Quest) int { return a.Ord - b.Ord })
			ords := make([]int, len(list))
			for i, q := range list {
				ords[i] = q.Ord
			}
			if !slices.Equal(ords, []int{1, 2, 3, 4}) {
				add("quest_track_ord", fmt.Sprintf("%s#g%d", w, g), fmt.Sprintf("grade %d needs four quests with ord 1..4, has ords %v", g, ords), true)
			}
			// quest_band_order: lo and hi never decrease inside a grade and the band mean strictly rises
			for i, q := range list {
				lo, hi := q.Band[0], q.Band[1]
				if lo < 1 || hi > 5 || lo > hi {
					add("quest_band_order", q.ID, fmt.Sprintf("band %v must satisfy 1 <= lo <= hi <= 5", q.Band), true)
				}
				if i > 0 {
					p := list[i-1].Band
					if lo < p[0] || hi < p[1] || mean(q.Band) <= mean(p) {
						add("quest_band_order", q.ID, fmt.Sprintf("band %v must not drop below %v and its mean must rise", q.Band, p), true)
					}
				}
			}
		}
		// quest_grade_start: the first band of grade g starts above the start of g-1 and below the end of g-1
		for g := 2; g <= trackMaxGrade; g++ {
			cur, prev := perGrade[g], perGrade[g-1]
			if len(cur) == 0 || len(prev) == 0 {
				continue
			}
			start, pstart, pend := mean(cur[0].Band), mean(prev[0].Band), mean(prev[len(prev)-1].Band)
			if start <= pstart || start >= pend {
				add("quest_grade_start", cur[0].ID, fmt.Sprintf("grade %d starts at %.1f, it must sit above %.1f and below %.1f", g, start, pstart, pend), true)
			}
		}
		// quest_requires: a known quest of the same world that comes earlier in the track (so no cycle)
		for _, q := range quests {
			if q.Requires == "" {
				continue
			}
			r, ok := byID[q.Requires]
			if !ok || r.World != q.World || r.ID == q.ID || r.Grade > q.Grade || (r.Grade == q.Grade && r.Ord >= q.Ord) {
				add("quest_requires", q.ID, "requires "+q.Requires+" must be a track quest of the world that comes before it", true)
			}
		}
		// questions of the world
		bank := map[string]int{}   // published inside the band, per quest
		perGradeQ := map[int]int{} // published per grade
		approvedQ := 0
		for _, qf := range f.QuestionFiles {
			for _, q := range qf.Questions {
				if !strings.HasPrefix(q.ID, w+".") || q.Status == content.StatusRetired {
					continue
				}
				pub := q.Status == content.StatusPublished
				if pub && approved[q.ID] {
					approvedQ++
				}
				qu, ok := byID[q.Quest]
				if !ok || len(qu.Band) != 2 {
					continue
				}
				in := q.Grade == qu.Grade && q.Difficulty >= qu.Band[0] && q.Difficulty <= qu.Band[1]
				if !in {
					add("question_band", q.ID, fmt.Sprintf("grade %d difficulty %d is outside quest %s (grade %d, band %v)", q.Grade, q.Difficulty, qu.ID, qu.Grade, qu.Band), true)
				}
				if pub {
					perGradeQ[qu.Grade]++
					if in {
						bank[qu.ID]++
					}
				}
			}
		}
		for _, q := range quests {
			if len(q.Band) == 2 && bank[q.ID] < trackMinBank {
				add("quest_min_bank", q.ID, fmt.Sprintf("%d published questions inside the band, needs at least %d", bank[q.ID], trackMinBank), true)
			}
		}
		for g := 1; g <= trackMaxGrade; g++ {
			if g > trackCoreGrades && len(perGrade[g]) == 0 {
				continue
			}
			switch n := perGradeQ[g]; {
			case n < trackGradeHard:
				add("grade_floor", fmt.Sprintf("%s#g%d", w, g), fmt.Sprintf("%d published questions in grade %d, the hard floor is %d", n, g, trackGradeHard), true)
			case n < trackGradeSoft:
				add("grade_floor", fmt.Sprintf("%s#g%d", w, g), fmt.Sprintf("%d published questions in grade %d, the target is %d", n, g, trackGradeSoft), false)
			}
		}
		if approvedQ < trackWorldApproved {
			add("world_min_approved", w, fmt.Sprintf("%d approved 3D questions, the floor is %d", approvedQ, trackWorldApproved), true)
		}
	}
	return out
}
