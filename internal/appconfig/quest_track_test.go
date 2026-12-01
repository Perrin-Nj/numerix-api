package appconfig

import "testing"

func TestQuestTrackDefaultIsOffAndBadValuesAreRefused(t *testing.T) {
	p := platformDefault(false)
	if len(p.QuestTrack.Worlds) != 0 || p.QuestTrack.MinCorrect != 3 || p.QuestTrack.PlacementMastery != 0.7 {
		t.Fatalf("default quest_track = %+v", p.QuestTrack)
	}
	if err := p.check(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*QuestTrack){
		"min_correct 0":        func(q *QuestTrack) { q.MinCorrect = 0 },
		"min_correct 6":        func(q *QuestTrack) { q.MinCorrect = 6 },
		"mastery 2":            func(q *QuestTrack) { q.PlacementMastery = 2 },
		"bad world":            func(q *QuestTrack) { q.Worlds = []string{"Not A World"} },
		"band decreasing":      func(q *QuestTrack) { q.Bands["1"] = [][]int{{2, 3}, {1, 2}, {3, 4}, {4, 5}} },
		"band out of range":    func(q *QuestTrack) { q.Bands["2"] = [][]int{{1, 3}, {2, 3}, {3, 4}, {4, 6}} },
		"unknown grade":        func(q *QuestTrack) { q.Bands["5"] = [][]int{{1, 2}, {2, 3}, {3, 4}, {4, 5}} },
		"three bands in grade": func(q *QuestTrack) { q.Bands["3"] = [][]int{{2, 3}, {3, 4}, {4, 5}} },
	} {
		q := platformDefault(false)
		q.QuestTrack.Bands = QuestTrackDefaultBands()
		mut(&q.QuestTrack)
		if q.check() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
