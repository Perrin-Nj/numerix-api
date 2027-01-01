package content

import (
	"fmt"
	"slices"
	"sort"
)

// medianDiff returns the median difficulty of ds (ds not empty; the upper middle for an even count).
func medianDiff(ds []int) int {
	s := slices.Clone(ds)
	sort.Ints(s)
	return s[len(s)/2]
}

// GradeRamp is B0: the difficulty ramp across school years and quests of one world. Only published questions count.
//   - grade_floor: per skill, the lowest difficulty must rise strictly from one served grade to the next.
//   - band_order: per skill, the median difficulty must rise strictly too, and quest k+1 of a single grade must have
//     a higher median than quest k (by Ord).
//
// It applies only where the higher grade is 5 or 6, so data for grades 1 to 4 keeps passing unchanged.
func (e *Env) GradeRamp(world string, qs []*Question, quests []Quest) []Issue {
	bySkill := map[string]map[int][]int{}
	byQuest := map[string][]int{}
	for _, q := range qs {
		if q.Status != StatusPublished {
			continue
		}
		if bySkill[q.Skill] == nil {
			bySkill[q.Skill] = map[int][]int{}
		}
		bySkill[q.Skill][q.Grade] = append(bySkill[q.Skill][q.Grade], q.Difficulty)
		byQuest[q.Quest] = append(byQuest[q.Quest], q.Difficulty)
	}
	var out []Issue
	skills := make([]string, 0, len(bySkill))
	for s := range bySkill {
		skills = append(skills, s)
	}
	sort.Strings(skills)
	for _, s := range skills {
		grades := make([]int, 0, 6)
		for g := range bySkill[s] {
			grades = append(grades, g)
		}
		sort.Ints(grades)
		for i := 1; i < len(grades); i++ {
			lo, hi := grades[i-1], grades[i]
			if hi < 5 {
				continue
			}
			a, b := bySkill[s][lo], bySkill[s][hi]
			if slices.Min(b) <= slices.Min(a) {
				out = append(out, Issue{Code: "grade_floor", Field: world + ":" + s, Message: fmt.Sprintf("grade %d easiest difficulty %d must be above grade %d (%d)", hi, slices.Min(b), lo, slices.Min(a))})
			}
			if medianDiff(b) <= medianDiff(a) {
				out = append(out, Issue{Code: "band_order", Field: world + ":" + s, Message: fmt.Sprintf("grade %d median difficulty %d must be above grade %d (%d)", hi, medianDiff(b), lo, medianDiff(a))})
			}
		}
	}
	var own []Quest // single-grade quests at grade 5 or 6 only, in play order
	for _, qu := range quests {
		if qu.World == world && qu.GradeMin == qu.GradeMax && qu.GradeMin >= 5 && len(byQuest[qu.ID]) > 0 {
			own = append(own, qu)
		}
	}
	sort.SliceStable(own, func(i, j int) bool { return own[i].Ord < own[j].Ord })
	for i := 1; i < len(own); i++ {
		p, c := own[i-1], own[i]
		if p.GradeMin == c.GradeMin && medianDiff(byQuest[c.ID]) <= medianDiff(byQuest[p.ID]) {
			out = append(out, Issue{Code: "band_order", Field: c.ID, Message: fmt.Sprintf("quest %s median difficulty %d must be above %s (%d)", c.ID, medianDiff(byQuest[c.ID]), p.ID, medianDiff(byQuest[p.ID]))})
		}
	}
	return out
}
