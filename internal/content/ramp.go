package content

import (
	"fmt"
	"slices"
	"sort"
)

// rampTol is the smallest mean rise that counts as "strictly rising".
const rampTol = 0.05

func meanDiff(ds []int) float64 {
	s := 0
	for _, d := range ds {
		s += d
	}
	return float64(s) / float64(len(ds))
}

// GradeRamp is B0: the difficulty ramp across school years and quests of one world. Only published questions count.
//   - ramp_grade, per skill: the lowest difficulty must not drop from one served grade to the next, and the lowest
//     or the mean must rise. Per world: the mean difficulty of each served grade must rise by more than 0.05.
//   - ramp_quest: quest k+1 of a single grade must have a mean difficulty above quest k (by Ord) by more than 0.05.
//
// It applies only where the higher grade is 5 or 6, so data for grades 1 to 4 keeps passing unchanged.
func (e *Env) GradeRamp(world string, qs []*Question, quests []Quest) []Issue {
	bySkill := map[string]map[int][]int{}
	byGrade := map[int][]int{}
	byQuest := map[string][]int{}
	for _, q := range qs {
		if q.Status != StatusPublished {
			continue
		}
		if bySkill[q.Skill] == nil {
			bySkill[q.Skill] = map[int][]int{}
		}
		bySkill[q.Skill][q.Grade] = append(bySkill[q.Skill][q.Grade], q.Difficulty)
		byGrade[q.Grade] = append(byGrade[q.Grade], q.Difficulty)
		byQuest[q.Quest] = append(byQuest[q.Quest], q.Difficulty)
	}
	var out []Issue
	sortedGrades := func(m map[int][]int) []int {
		gs := make([]int, 0, 6)
		for g := range m {
			gs = append(gs, g)
		}
		sort.Ints(gs)
		return gs
	}
	skills := make([]string, 0, len(bySkill))
	for s := range bySkill {
		skills = append(skills, s)
	}
	sort.Strings(skills)
	for _, s := range skills {
		grades := sortedGrades(bySkill[s])
		for i := 1; i < len(grades); i++ {
			lo, hi := grades[i-1], grades[i]
			if hi < 5 {
				continue
			}
			a, b := bySkill[s][lo], bySkill[s][hi]
			minA, minB := slices.Min(a), slices.Min(b)
			if minB < minA || (minB == minA && meanDiff(b) < meanDiff(a)+rampTol) {
				out = append(out, Issue{Code: "ramp_grade", Field: world + ":" + s, Message: fmt.Sprintf("grade %d easiest difficulty %d (mean %.2f) must not fall below grade %d (%d, mean %.2f) and one must rise", hi, minB, meanDiff(b), lo, minA, meanDiff(a))})
			}
		}
	}
	grades := sortedGrades(byGrade)
	for i := 1; i < len(grades); i++ {
		lo, hi := grades[i-1], grades[i]
		if hi < 5 {
			continue
		}
		if ml, mh := meanDiff(byGrade[lo]), meanDiff(byGrade[hi]); mh < ml+rampTol {
			out = append(out, Issue{Code: "ramp_grade", Field: world, Message: fmt.Sprintf("grade %d mean difficulty %.2f must be above grade %d (%.2f)", hi, mh, lo, ml)})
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
		if mp, mc := meanDiff(byQuest[p.ID]), meanDiff(byQuest[c.ID]); p.GradeMin == c.GradeMin && mc < mp+rampTol {
			out = append(out, Issue{Code: "ramp_quest", Field: c.ID, Message: fmt.Sprintf("quest %s mean difficulty %.2f must be above %s (%.2f)", c.ID, mc, p.ID, mp)})
		}
	}
	return out
}

// HasUpperGrades reports whether qs holds a published question of grade 5 or 6.
func HasUpperGrades(qs []*Question) bool {
	for _, q := range qs {
		if q.Status == StatusPublished && q.Grade >= 5 {
			return true
		}
	}
	return false
}
